package analytics

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/buildtrace"
)

// TelemetryEvent represents a single validated, privacy-safe product event.
type TelemetryEvent struct {
	EventID           string         `json:"event_id"`
	OccurredAt        time.Time      `json:"occurred_at"`
	VisitorID         string         `json:"visitor_id"`
	SessionID         string         `json:"session_id"`
	OwnerHash         string         `json:"owner_hash"`
	TrafficClass      TrafficClass   `json:"traffic_class"`
	Source            string         `json:"source"` // web | api | worker
	EventName         string         `json:"event_name"`
	BoardFQBN         string         `json:"board_fqbn"`
	CoreVersion       string         `json:"core_version"`
	JobID             string         `json:"job_id"`
	Device            DeviceInfo     `json:"-"`
	Attribution       Attribution    `json:"-"`
	SupportsWebSerial *bool          `json:"supports_webserial,omitempty"`
	SupportsWebUSB    *bool          `json:"supports_webusb,omitempty"`
	DurationDeltaSec  int            `json:"duration_delta_sec,omitempty"`
	Meta              map[string]any `json:"meta,omitempty"`
}

// BuildFact captures the authoritative, de-identified outcome of a build job for permanent retention.
type BuildFact struct {
	JobID            string
	CreatedAt        time.Time
	FinishedAt       *time.Time
	VisitorID        string
	OwnerHash        string
	TrafficClass     TrafficClass
	BaseFQBN         string
	FullFQBN         string
	ArchPool         string
	CoreVersion      string
	OptionsSummary   string
	Status           string
	NoCache          bool
	CacheHit         bool
	StandardLink     bool
	LinkMode         string
	LinkReason       string
	PCHClass         string
	CompileMS        int
	QueueMS          int
	E2EMS            int
	PrepareMS        int
	GateMS           int
	PublishMS        int
	Stages           *buildtrace.Stages
	FirmwareSize     int
	FlashBytes       int
	RAMBytes         int
	Libraries        []string
	FailureCategory  string
	MissingHeader    string
	ErrorFingerprint string
	Device           DeviceInfo
	Channel          string
	Backfilled       bool
}

// WorkerSample persists periodic host/worker resource and cache health metrics across restarts.
type WorkerSample struct {
	SampledAt           time.Time
	WorkerID            string
	CPUPct              float64
	MemPct              float64
	FreeMiB             int
	DiskUsedPct         float64
	ShmUsedMB           int
	SlotLimit           int
	SlotMax             int
	QueueDepth          int
	RunningJobs         int
	PGOK                bool
	NATSOK              bool
	CacheTotalBytes     int64
	CacheReclaimedBytes int64
	PressureReason      string
}

// GCRunRecord persists every acbe-gc and runtime cache sweep execution.
type GCRunRecord struct {
	RanAt           time.Time
	Source          string
	DryRun          bool
	JobsDeleted     int64
	CacheDeleted    int64
	EventsDeleted   int64
	SessionsDeleted int64
	BytesReclaimed  int64
	KeptBytes       int64
	DurationMS      int
	Notes           string
}

// BackfillSummary reports idempotent historical migration results.
type BackfillSummary struct {
	ScannedJobs         int64  `json:"scanned_jobs"`
	InsertedFacts       int64  `json:"inserted_facts"`
	SkippedExisting     int64  `json:"skipped_existing"`
	UpdatedSurveys      int64  `json:"updated_surveys"`
	UpdatedLibReqs      int64  `json:"updated_lib_requests"`
	RollupDaysRefreshed int    `json:"rollup_days_refreshed"`
	EarliestDay         string `json:"earliest_day"`
	LatestDay           string `json:"latest_day"`
}

// Store manages durable PostgreSQL analytics persistence, async buffered ingestion,
// incremental rollups, historical backfill, and Ops Center queries.
type Store struct {
	pool      *pgxpool.Pool
	secret    []byte
	eventCh   chan TelemetryEvent
	factCh    chan BuildFact
	sampleCh  chan WorkerSample
	stopCh    chan struct{}
	wg        sync.WaitGroup
	closeOnce sync.Once
	dropped   atomic.Int64

	// Lightweight in-process query cache (10s TTL) to protect 4C4G PostgreSQL under repeated UI polls.
	cacheMu sync.RWMutex
	qCache  map[string]cachedQuery
}

type cachedQuery struct {
	expiresAt time.Time
	payload   []byte
}

func NewStore(pool *pgxpool.Pool, secret []byte) *Store {
	s := &Store{
		pool:     pool,
		secret:   append([]byte(nil), secret...),
		eventCh:  make(chan TelemetryEvent, 2048),
		factCh:   make(chan BuildFact, 512),
		sampleCh: make(chan WorkerSample, 128),
		stopCh:   make(chan struct{}),
		qCache:   make(map[string]cachedQuery),
	}
	if pool != nil {
		s.wg.Add(1)
		go s.drainLoop()
	}
	return s
}

// Close flushes all buffered telemetry synchronously before process exit.
func (s *Store) Close() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() {
		close(s.stopCh)
		s.wg.Wait()
	})
}

func (s *Store) DroppedCount() int64 {
	if s == nil {
		return 0
	}
	return s.dropped.Load()
}

func (s *Store) InvalidateCache() {
	if s == nil {
		return
	}
	s.cacheMu.Lock()
	s.qCache = make(map[string]cachedQuery)
	s.cacheMu.Unlock()
}

func (s *Store) GetCached(key string) ([]byte, bool) {
	if s == nil {
		return nil, false
	}
	s.cacheMu.RLock()
	ent, ok := s.qCache[key]
	s.cacheMu.RUnlock()
	if !ok || time.Now().After(ent.expiresAt) {
		return nil, false
	}
	return ent.payload, true
}

func (s *Store) PutCached(key string, payload []byte, ttl time.Duration) {
	if s == nil || ttl <= 0 {
		return
	}
	s.cacheMu.Lock()
	if len(s.qCache) > 128 {
		now := time.Now()
		for k, v := range s.qCache {
			if now.After(v.expiresAt) {
				delete(s.qCache, k)
			}
		}
		if len(s.qCache) > 128 {
			s.qCache = make(map[string]cachedQuery)
		}
	}
	s.qCache[key] = cachedQuery{expiresAt: time.Now().Add(ttl), payload: payload}
	s.cacheMu.Unlock()
}

// EnqueueEvent non-blockingly queues an event for async DB persistence.
// Never blocks HTTP requests or builds.
func (s *Store) EnqueueEvent(ev TelemetryEvent) bool {
	if s == nil || s.pool == nil {
		return false
	}
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = time.Now().UTC()
	}
	select {
	case s.eventCh <- ev:
		return true
	default:
		s.dropped.Add(1)
		return false
	}
}

// EnqueueBuildFact non-blockingly queues an authoritative build outcome for durable persistence.
func (s *Store) EnqueueBuildFact(f BuildFact) bool {
	if s == nil || s.pool == nil {
		return false
	}
	select {
	case s.factCh <- f:
		return true
	default:
		s.dropped.Add(1)
		return false
	}
}

// EnqueueWorkerSample non-blockingly queues a periodic worker host/cache snapshot.
func (s *Store) EnqueueWorkerSample(ws WorkerSample) bool {
	if s == nil || s.pool == nil {
		return false
	}
	if ws.SampledAt.IsZero() {
		ws.SampledAt = time.Now().UTC()
	}
	select {
	case s.sampleCh <- ws:
		return true
	default:
		s.dropped.Add(1)
		return false
	}
}

func (s *Store) drainLoop() {
	defer s.wg.Done()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	var events []TelemetryEvent
	var facts []BuildFact
	var samples []WorkerSample

	flush := func() {
		if len(events) == 0 && len(facts) == 0 && len(samples) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for _, ev := range events {
			if err := s.WriteEventSync(ctx, ev); err != nil {
				log.Printf("[analytics] write event %s: %v", ev.EventName, err)
			}
		}
		for _, f := range facts {
			if err := s.UpsertBuildFactSync(ctx, f); err != nil {
				log.Printf("[analytics] write build fact %s: %v", f.JobID, err)
			}
		}
		for _, ws := range samples {
			if err := s.WriteWorkerSampleSync(ctx, ws); err != nil {
				log.Printf("[analytics] write worker sample: %v", err)
			}
		}
		events = events[:0]
		facts = facts[:0]
		samples = samples[:0]
	}

	for {
		select {
		case ev := <-s.eventCh:
			events = append(events, ev)
			if len(events) >= 40 {
				flush()
			}
		case f := <-s.factCh:
			facts = append(facts, f)
			if len(facts) >= 20 {
				flush()
			}
		case ws := <-s.sampleCh:
			samples = append(samples, ws)
			if len(samples) >= 10 {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-s.stopCh:
			// Drain everything remaining cleanly before shutdown!
			for {
				select {
				case ev := <-s.eventCh:
					events = append(events, ev)
				case f := <-s.factCh:
					facts = append(facts, f)
				case ws := <-s.sampleCh:
					samples = append(samples, ws)
				default:
					flush()
					return
				}
			}
		}
	}
}

// WriteEventSync idempotently writes a single event and updates visitor/session/day rollups
// ONLY if the event_id has never been processed before.
func (s *Store) WriteEventSync(ctx context.Context, ev TelemetryEvent) error {
	if s == nil || s.pool == nil {
		return nil
	}
	if !AllowedEventNames[ev.EventName] {
		return nil
	}
	if ev.EventID == "" {
		ev.EventID = NewAnonymousID("evt_")
	}
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = time.Now().UTC()
	}
	if ev.TrafficClass == "" {
		ev.TrafficClass = TrafficExternal
	}
	if ev.Source == "" {
		ev.Source = "web"
	}
	if ev.VisitorID == "" {
		if ev.OwnerHash != "" {
			ev.VisitorID = "own_" + ev.OwnerHash[:min(24, len(ev.OwnerHash))]
		} else {
			ev.VisitorID = NewAnonymousID("anon_")
		}
	}
	if ev.Device.DeviceType == "" {
		ev.Device.DeviceType = "unknown"
	}
	if ev.Device.OSFamily == "" {
		ev.Device.OSFamily = "unknown"
	}
	if ev.Device.BrowserFamily == "" {
		ev.Device.BrowserFamily = "unknown"
	}
	if ev.Attribution.Channel == "" {
		ev.Attribution.Channel = "unknown"
	}

	bjDay := BJDayString(ev.OccurredAt)
	bjHour := BJHourStart(ev.OccurredAt)
	metaBytes, _ := json.Marshal(SanitizeMeta(ev.Meta))

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 1. Strict idempotency gate via PRIMARY KEY (event_id)
	if ev.JobID != "" {
		// Serialize the API event and worker fact even when neither row exists yet.
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 8831))", ev.JobID); err != nil {
			return err
		}
	}
	var insertedID string
	err = tx.QueryRow(ctx, `
		INSERT INTO analytics_events (
			event_id, occurred_at, bj_day, bj_hour, visitor_id, session_id, owner_hash,
			traffic_class, source, event_name, board_fqbn, core_version, job_id, meta
		) VALUES ($1,$2,$3::date,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14::jsonb)
		ON CONFLICT (event_id) DO NOTHING
		RETURNING event_id
	`, ev.EventID, ev.OccurredAt, bjDay, bjHour, ev.VisitorID, ev.SessionID, ev.OwnerHash,
		string(ev.TrafficClass), ev.Source, ev.EventName, sanitizeTag(ev.BoardFQBN, 80),
		sanitizeTag(ev.CoreVersion, 32), sanitizeTag(ev.JobID, 64), string(metaBytes)).Scan(&insertedID)
	if err != nil {
		// pgx.ErrNoRows means duplicate event_id -> idempotent no-op!
		if strings.Contains(err.Error(), "no rows") {
			return nil
		}
		return err
	}

	isPV := 0
	if ev.EventName == "page_view" {
		isPV = 1
	}
	isDL := 0
	if ev.EventName == "firmware_download" && ev.Source == "api" {
		isDL = 1
	}
	isConn := 0
	if ev.EventName == "device_connect" {
		isConn = 1
	}
	isFlashStart := 0
	if ev.EventName == "flash_start" {
		isFlashStart = 1
	}
	isFlashOK := 0
	if ev.EventName == "flash_succeeded" {
		isFlashOK = 1
	}
	isFlashFail := 0
	if ev.EventName == "flash_failed" {
		isFlashFail = 1
	}
	durDelta := ev.DurationDeltaSec
	if durDelta < 0 {
		durDelta = 0
	}
	if durDelta > 1800 {
		durDelta = 1800
	}
	stage := StageForEvent(ev.EventName)

	// 2. Upsert session (counts new session cleanly)
	newSessionInc := 0
	if ev.SessionID != "" {
		var wasNew bool
		err = tx.QueryRow(ctx, `
			INSERT INTO analytics_sessions (
				session_id, visitor_id, owner_hash, traffic_class, bj_day,
				started_at, last_event_at, duration_sec, pageviews,
				channel, utm_source, utm_medium, utm_campaign, utm_content, referrer_domain,
				device_type, os_family, browser_family, supports_webserial, supports_webusb,
				furthest_stage, did_download, did_connect, did_flash_start, did_flash_ok, did_flash_fail
			) VALUES (
				$1,$2,$3,$4,$5::date,
				$6,$6,$7,$8,
				$9,$10,$11,$12,$13,$14,
				$15,$16,$17,$18,$19,
				$20,$21,$22,$23,$24,$25
			)
			ON CONFLICT (session_id) DO UPDATE SET
				owner_hash = CASE WHEN analytics_sessions.owner_hash = '' THEN EXCLUDED.owner_hash ELSE analytics_sessions.owner_hash END,
				traffic_class = CASE WHEN EXCLUDED.traffic_class IN ('admin_internal','ai_test','automated_test','warmup') THEN EXCLUDED.traffic_class ELSE analytics_sessions.traffic_class END,
				last_event_at = GREATEST(analytics_sessions.last_event_at, EXCLUDED.last_event_at),
				duration_sec = LEAST(14400, GREATEST(analytics_sessions.duration_sec + EXCLUDED.duration_sec, EXTRACT(EPOCH FROM (GREATEST(analytics_sessions.last_event_at, EXCLUDED.last_event_at) - analytics_sessions.started_at))::int)),
				pageviews = analytics_sessions.pageviews + EXCLUDED.pageviews,
				channel = CASE WHEN analytics_sessions.channel IN ('unknown','direct') AND EXCLUDED.channel NOT IN ('unknown','direct') THEN EXCLUDED.channel ELSE analytics_sessions.channel END,
				utm_source = CASE WHEN analytics_sessions.utm_source = '' THEN EXCLUDED.utm_source ELSE analytics_sessions.utm_source END,
				utm_medium = CASE WHEN analytics_sessions.utm_medium = '' THEN EXCLUDED.utm_medium ELSE analytics_sessions.utm_medium END,
				utm_campaign = CASE WHEN analytics_sessions.utm_campaign = '' THEN EXCLUDED.utm_campaign ELSE analytics_sessions.utm_campaign END,
				utm_content = CASE WHEN analytics_sessions.utm_content = '' THEN EXCLUDED.utm_content ELSE analytics_sessions.utm_content END,
				referrer_domain = CASE WHEN analytics_sessions.referrer_domain = '' THEN EXCLUDED.referrer_domain ELSE analytics_sessions.referrer_domain END,
				device_type = CASE WHEN analytics_sessions.device_type = 'unknown' THEN EXCLUDED.device_type ELSE analytics_sessions.device_type END,
				os_family = CASE WHEN analytics_sessions.os_family = 'unknown' THEN EXCLUDED.os_family ELSE analytics_sessions.os_family END,
				browser_family = CASE WHEN analytics_sessions.browser_family = 'unknown' THEN EXCLUDED.browser_family ELSE analytics_sessions.browser_family END,
				supports_webserial = COALESCE(EXCLUDED.supports_webserial, analytics_sessions.supports_webserial),
				supports_webusb = COALESCE(EXCLUDED.supports_webusb, analytics_sessions.supports_webusb),
				furthest_stage = GREATEST(analytics_sessions.furthest_stage, EXCLUDED.furthest_stage),
				did_download = analytics_sessions.did_download OR EXCLUDED.did_download,
				did_connect = analytics_sessions.did_connect OR EXCLUDED.did_connect,
				did_flash_start = analytics_sessions.did_flash_start OR EXCLUDED.did_flash_start,
				did_flash_ok = analytics_sessions.did_flash_ok OR EXCLUDED.did_flash_ok,
				did_flash_fail = analytics_sessions.did_flash_fail OR EXCLUDED.did_flash_fail
			RETURNING (xmax = 0)
		`, ev.SessionID, ev.VisitorID, ev.OwnerHash, string(ev.TrafficClass), bjDay,
			ev.OccurredAt, durDelta, isPV,
			ev.Attribution.Channel, ev.Attribution.UTMSource, ev.Attribution.UTMMedium, ev.Attribution.UTMCampaign, ev.Attribution.UTMContent, ev.Attribution.ReferrerDomain,
			ev.Device.DeviceType, ev.Device.OSFamily, ev.Device.BrowserFamily, ev.SupportsWebSerial, ev.SupportsWebUSB,
			stage, isDL > 0, isConn > 0, isFlashStart > 0, isFlashOK > 0, isFlashFail > 0).Scan(&wasNew)
		if err != nil {
			return err
		}
		if wasNew {
			newSessionInc = 1
		}
	}

	// 3. Upsert visitor master record (with exact consecutive-day streak tracking!)
	_, err = tx.Exec(ctx, `
		INSERT INTO analytics_visitors (
			visitor_id, traffic_class, first_seen_at, last_seen_at, first_seen_day, last_active_day,
			first_channel, first_source, first_medium, first_campaign, first_referrer_domain,
			device_type, os_family, browser_family, supports_webserial, supports_webusb,
			total_sessions, total_pageviews, total_downloads, total_flashes,
			current_streak_days, max_streak_days
		) VALUES (
			$1,$2,$3,$3,$4::date,$4::date,
			$5,$6,$7,$8,$9,
			$10,$11,$12,$13,$14,
			$15,$16,$17,$18,
			1,1
		)
		ON CONFLICT (visitor_id) DO UPDATE SET
			traffic_class = CASE WHEN EXCLUDED.traffic_class IN ('admin_internal','ai_test','automated_test','warmup') THEN EXCLUDED.traffic_class ELSE analytics_visitors.traffic_class END,
			first_seen_at = LEAST(analytics_visitors.first_seen_at, EXCLUDED.first_seen_at),
			first_seen_day = LEAST(analytics_visitors.first_seen_day, EXCLUDED.first_seen_day),
			last_seen_at = GREATEST(analytics_visitors.last_seen_at, EXCLUDED.last_seen_at),
			first_channel = CASE WHEN analytics_visitors.first_channel IN ('unknown','direct') AND EXCLUDED.first_channel NOT IN ('unknown','direct') THEN EXCLUDED.first_channel ELSE analytics_visitors.first_channel END,
			first_source = CASE WHEN analytics_visitors.first_source = '' THEN EXCLUDED.first_source ELSE analytics_visitors.first_source END,
			first_medium = CASE WHEN analytics_visitors.first_medium = '' THEN EXCLUDED.first_medium ELSE analytics_visitors.first_medium END,
			first_campaign = CASE WHEN analytics_visitors.first_campaign = '' THEN EXCLUDED.first_campaign ELSE analytics_visitors.first_campaign END,
			first_referrer_domain = CASE WHEN analytics_visitors.first_referrer_domain = '' THEN EXCLUDED.first_referrer_domain ELSE analytics_visitors.first_referrer_domain END,
			device_type = CASE WHEN analytics_visitors.device_type = 'unknown' THEN EXCLUDED.device_type ELSE analytics_visitors.device_type END,
			os_family = CASE WHEN analytics_visitors.os_family = 'unknown' THEN EXCLUDED.os_family ELSE analytics_visitors.os_family END,
			browser_family = CASE WHEN analytics_visitors.browser_family = 'unknown' THEN EXCLUDED.browser_family ELSE analytics_visitors.browser_family END,
			supports_webserial = COALESCE(EXCLUDED.supports_webserial, analytics_visitors.supports_webserial),
			supports_webusb = COALESCE(EXCLUDED.supports_webusb, analytics_visitors.supports_webusb),
			total_sessions = analytics_visitors.total_sessions + EXCLUDED.total_sessions,
			total_pageviews = analytics_visitors.total_pageviews + EXCLUDED.total_pageviews,
			total_downloads = analytics_visitors.total_downloads + EXCLUDED.total_downloads,
			total_flashes = analytics_visitors.total_flashes + EXCLUDED.total_flashes,
			current_streak_days = CASE
				WHEN EXCLUDED.last_active_day = analytics_visitors.last_active_day THEN analytics_visitors.current_streak_days
				WHEN EXCLUDED.last_active_day = analytics_visitors.last_active_day + 1 THEN analytics_visitors.current_streak_days + 1
				WHEN EXCLUDED.last_active_day > analytics_visitors.last_active_day + 1 THEN 1
				ELSE analytics_visitors.current_streak_days
			END,
			max_streak_days = GREATEST(analytics_visitors.max_streak_days, CASE
				WHEN EXCLUDED.last_active_day = analytics_visitors.last_active_day + 1 THEN analytics_visitors.current_streak_days + 1
				ELSE analytics_visitors.current_streak_days
			END),
			last_active_day = GREATEST(analytics_visitors.last_active_day, EXCLUDED.last_active_day)
	`, ev.VisitorID, string(ev.TrafficClass), ev.OccurredAt, bjDay,
		ev.Attribution.Channel, ev.Attribution.UTMSource, ev.Attribution.UTMMedium, ev.Attribution.UTMCampaign, ev.Attribution.ReferrerDomain,
		ev.Device.DeviceType, ev.Device.OSFamily, ev.Device.BrowserFamily, ev.SupportsWebSerial, ev.SupportsWebUSB,
		newSessionInc, isPV, isDL, isFlashOK)
	if err != nil {
		return err
	}

	// 4. Upsert daily visitor activity set (exact DAU/WAU/MAU & cohort retention basis!)
	_, err = tx.Exec(ctx, `
		INSERT INTO analytics_visitor_days (
			bj_day, visitor_id, traffic_class, channel, device_type, os_family, browser_family,
			pageviews, sessions, duration_sec,
			opened_editor, edited_code, selected_board,
			downloads, connect_devices, flash_starts, flash_successes, flash_failures
		) VALUES (
			$1::date,$2,$3,$4,$5,$6,$7,
			$8,$9,$10,
			$11,$12,$13,
			$14,$15,$16,$17,$18
		)
		ON CONFLICT (bj_day, visitor_id) DO UPDATE SET
			traffic_class = CASE WHEN EXCLUDED.traffic_class IN ('admin_internal','ai_test','automated_test','warmup') THEN EXCLUDED.traffic_class ELSE analytics_visitor_days.traffic_class END,
			channel = CASE WHEN analytics_visitor_days.channel IN ('unknown','direct') AND EXCLUDED.channel NOT IN ('unknown','direct') THEN EXCLUDED.channel ELSE analytics_visitor_days.channel END,
			device_type = CASE WHEN analytics_visitor_days.device_type = 'unknown' THEN EXCLUDED.device_type ELSE analytics_visitor_days.device_type END,
			os_family = CASE WHEN analytics_visitor_days.os_family = 'unknown' THEN EXCLUDED.os_family ELSE analytics_visitor_days.os_family END,
			browser_family = CASE WHEN analytics_visitor_days.browser_family = 'unknown' THEN EXCLUDED.browser_family ELSE analytics_visitor_days.browser_family END,
			pageviews = analytics_visitor_days.pageviews + EXCLUDED.pageviews,
			sessions = analytics_visitor_days.sessions + EXCLUDED.sessions,
			duration_sec = LEAST(28800, analytics_visitor_days.duration_sec + EXCLUDED.duration_sec),
			opened_editor = analytics_visitor_days.opened_editor OR EXCLUDED.opened_editor,
			edited_code = analytics_visitor_days.edited_code OR EXCLUDED.edited_code,
			selected_board = analytics_visitor_days.selected_board OR EXCLUDED.selected_board,
			downloads = analytics_visitor_days.downloads + EXCLUDED.downloads,
			connect_devices = analytics_visitor_days.connect_devices + EXCLUDED.connect_devices,
			flash_starts = analytics_visitor_days.flash_starts + EXCLUDED.flash_starts,
			flash_successes = analytics_visitor_days.flash_successes + EXCLUDED.flash_successes,
			flash_failures = analytics_visitor_days.flash_failures + EXCLUDED.flash_failures
	`, bjDay, ev.VisitorID, string(ev.TrafficClass), ev.Attribution.Channel, ev.Device.DeviceType, ev.Device.OSFamily, ev.Device.BrowserFamily,
		isPV, newSessionInc, durDelta,
		ev.EventName == "editor_open",
		ev.EventName == "code_edit",
		ev.EventName == "board_select",
		isDL, isConn, isFlashStart, isFlashOK, isFlashFail)
	if err != nil {
		return err
	}

	// 5. Link authoritative firmware downloads and flash outcomes back to analytics_build_facts!
	if ev.JobID != "" && (isDL > 0 || isFlashStart > 0 || isFlashOK > 0 || isFlashFail > 0) {
		_, err = tx.Exec(ctx, `
			UPDATE analytics_build_facts SET
				downloaded = downloaded OR $2,
				download_count = download_count + $3,
				flash_started = flash_started OR $4,
				flash_succeeded = flash_succeeded OR $5,
				flash_failed = flash_failed OR $6,
				updated_at = NOW()
			WHERE job_id = $1 AND owner_hash = $7
		`, ev.JobID, isDL > 0, isDL, isFlashStart > 0, isFlashOK > 0, isFlashFail > 0, ev.OwnerHash)
		if err != nil {
			return err
		}
	}

	// 6. Keep hourly rollup fresh for pageviews / downloads / flashes
	if isPV > 0 || isDL > 0 || isFlashStart > 0 || isFlashOK > 0 {
		_, err = tx.Exec(ctx, `
			INSERT INTO analytics_hourly_rollups (bj_hour, traffic_class, pageviews, downloads, flash_starts, flash_successes, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,NOW())
			ON CONFLICT (bj_hour, traffic_class) DO UPDATE SET
				pageviews = analytics_hourly_rollups.pageviews + EXCLUDED.pageviews,
				downloads = analytics_hourly_rollups.downloads + EXCLUDED.downloads,
				flash_starts = analytics_hourly_rollups.flash_starts + EXCLUDED.flash_starts,
				flash_successes = analytics_hourly_rollups.flash_successes + EXCLUDED.flash_successes,
				updated_at = NOW()
		`, bjHour, string(ev.TrafficClass), isPV, isDL, isFlashStart, isFlashOK)
		if err != nil {
			return err
		}
	}

	return tx.Commit(ctx)
}

// UpsertBuildFactSync durably records an authoritative build outcome in analytics_build_facts,
// updates visitor/visitor_days build counts ONLY on first insert (strict idempotency),
// and computes time-to-first-compile-success cleanly.
func (s *Store) UpsertBuildFactSync(ctx context.Context, f BuildFact) error {
	if s == nil || s.pool == nil || strings.TrimSpace(f.JobID) == "" {
		return nil
	}
	if f.CreatedAt.IsZero() {
		f.CreatedAt = time.Now().UTC()
	}
	if f.TrafficClass == "" {
		f.TrafficClass = TrafficExternal
	}
	if f.VisitorID == "" {
		if f.OwnerHash != "" {
			prefix := "own_"
			if f.Backfilled {
				prefix = "hist_"
			}
			f.VisitorID = prefix + f.OwnerHash[:min(24, len(f.OwnerHash))]
		} else {
			f.VisitorID = "anon_job_" + f.JobID[:min(16, len(f.JobID))]
		}
	}
	if f.Device.DeviceType == "" {
		f.Device.DeviceType = "unknown"
	}
	if f.Device.OSFamily == "" {
		f.Device.OSFamily = "unknown"
	}
	if f.Device.BrowserFamily == "" {
		f.Device.BrowserFamily = "unknown"
	}
	if f.Channel == "" {
		f.Channel = "unknown"
	}
	if f.Libraries == nil {
		f.Libraries = []string{}
	}

	bjDay := BJDayString(f.CreatedAt)
	bjHour := BJHourStart(f.CreatedAt)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Enrich from build_jobs server-side tags if not backfilled (captures exact traffic_class & visitor_id!)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 8831))", f.JobID); err != nil {
		return err
	}
	if !f.Backfilled && (f.TrafficClass == "" || f.VisitorID == "" || f.Channel == "unknown" || f.Device.DeviceType == "unknown") {
		var jTC, jVID, jCh, jDev, jOS, jBr string
		if qerr := tx.QueryRow(ctx, `
			SELECT COALESCE(traffic_class, 'external'), COALESCE(visitor_id, ''),
			       COALESCE(request_channel, 'unknown'), COALESCE(request_device, 'unknown'),
			       COALESCE(request_os, 'unknown'), COALESCE(request_browser, 'unknown')
			FROM build_jobs WHERE job_id = $1
		`, f.JobID).Scan(&jTC, &jVID, &jCh, &jDev, &jOS, &jBr); qerr == nil {
			if jTC != "" && (f.TrafficClass == "" || f.TrafficClass == TrafficExternal) {
				f.TrafficClass = TrafficClass(jTC)
			}
			if sv := SanitizeVisitorID(jVID); sv != "" && (f.VisitorID == "" || strings.HasPrefix(f.VisitorID, "own_") || strings.HasPrefix(f.VisitorID, "anon_job_")) {
				f.VisitorID = sv
			}
			if f.Channel == "unknown" && jCh != "" {
				f.Channel = jCh
			}
			if f.Device.DeviceType == "unknown" && jDev != "" {
				f.Device.DeviceType = jDev
			}
			if f.Device.OSFamily == "unknown" && jOS != "" {
				f.Device.OSFamily = jOS
			}
			if f.Device.BrowserFamily == "unknown" && jBr != "" {
				f.Device.BrowserFamily = jBr
			}
		}
	}

	// If VisitorID was derived from OwnerHash, try enriching from the most recent browser session for that OwnerHash!
	if f.OwnerHash != "" && (strings.HasPrefix(f.VisitorID, "own_") || f.Device.DeviceType == "unknown" || f.Channel == "unknown") {
		var sessVID, sessTC, sessCh, sessDev, sessOS, sessBr string
		err := tx.QueryRow(ctx, `
			SELECT visitor_id, traffic_class, channel, device_type, os_family, browser_family
			FROM analytics_sessions
			WHERE owner_hash = $1
			ORDER BY last_event_at DESC LIMIT 1
		`, f.OwnerHash).Scan(&sessVID, &sessTC, &sessCh, &sessDev, &sessOS, &sessBr)
		if err == nil {
			if sessVID != "" && strings.HasPrefix(f.VisitorID, "own_") {
				f.VisitorID = sessVID
			}
			if f.TrafficClass == TrafficExternal && (sessTC == string(TrafficAdminInternal) || sessTC == string(TrafficAITest) || sessTC == string(TrafficAutomatedTest)) {
				f.TrafficClass = TrafficClass(sessTC)
			}
			if f.Channel == "unknown" && sessCh != "" {
				f.Channel = sessCh
			}
			if f.Device.DeviceType == "unknown" && sessDev != "" {
				f.Device.DeviceType = sessDev
			}
			if f.Device.OSFamily == "unknown" && sessOS != "" {
				f.Device.OSFamily = sessOS
			}
			if f.Device.BrowserFamily == "unknown" && sessBr != "" {
				f.Device.BrowserFamily = sessBr
			}
		}
	}

	var wasNew bool
	err = tx.QueryRow(ctx, `
		INSERT INTO analytics_build_facts (
			job_id, created_at, finished_at, bj_day, bj_hour, visitor_id, owner_hash, traffic_class,
			base_fqbn, full_fqbn, arch_pool, core_version, options_summary, status,
			no_cache, cache_hit, standard_link, link_mode, link_reason, pch_class,
			compile_ms, queue_ms, e2e_ms, prepare_ms, gate_ms, publish_ms,
			firmware_size, flash_bytes, ram_bytes, libraries,
			failure_category, missing_header, error_fingerprint,
			device_type, os_family, browser_family, channel, backfilled, compile_stages, updated_at
		) VALUES (
			$1,$2,$3,$4::date,$5,$6,$7,$8,
			$9,$10,$11,$12,$13,$14,
			$15,$16,$17,$18,$19,$20,
			$21,$22,$23,$24,$25,$26,
			$27,$28,$29,$30,
			$31,$32,$33,
			$34,$35,$36,$37,$38,$39,NOW()
		)
		ON CONFLICT (job_id) DO UPDATE SET
			finished_at = COALESCE(EXCLUDED.finished_at, analytics_build_facts.finished_at),
			status = EXCLUDED.status,
			cache_hit = EXCLUDED.cache_hit,
			link_mode = CASE WHEN EXCLUDED.link_mode <> '' THEN EXCLUDED.link_mode ELSE analytics_build_facts.link_mode END,
			link_reason = CASE WHEN EXCLUDED.link_reason <> '' THEN EXCLUDED.link_reason ELSE analytics_build_facts.link_reason END,
			pch_class = CASE WHEN EXCLUDED.pch_class <> '' THEN EXCLUDED.pch_class ELSE analytics_build_facts.pch_class END,
			compile_ms = CASE WHEN EXCLUDED.compile_ms > 0 THEN EXCLUDED.compile_ms ELSE analytics_build_facts.compile_ms END,
			queue_ms = CASE WHEN EXCLUDED.queue_ms > 0 THEN EXCLUDED.queue_ms ELSE analytics_build_facts.queue_ms END,
			e2e_ms = CASE WHEN EXCLUDED.e2e_ms > 0 THEN EXCLUDED.e2e_ms ELSE analytics_build_facts.e2e_ms END,
			prepare_ms = CASE WHEN EXCLUDED.prepare_ms > 0 THEN EXCLUDED.prepare_ms ELSE analytics_build_facts.prepare_ms END,
			gate_ms = CASE WHEN EXCLUDED.gate_ms > 0 THEN EXCLUDED.gate_ms ELSE analytics_build_facts.gate_ms END,
			publish_ms = CASE WHEN EXCLUDED.publish_ms > 0 THEN EXCLUDED.publish_ms ELSE analytics_build_facts.publish_ms END,
			compile_stages = COALESCE(EXCLUDED.compile_stages, analytics_build_facts.compile_stages),
			firmware_size = GREATEST(analytics_build_facts.firmware_size, EXCLUDED.firmware_size),
			flash_bytes = GREATEST(analytics_build_facts.flash_bytes, EXCLUDED.flash_bytes),
			ram_bytes = GREATEST(analytics_build_facts.ram_bytes, EXCLUDED.ram_bytes),
			libraries = CASE WHEN cardinality(EXCLUDED.libraries) > 0 THEN EXCLUDED.libraries ELSE analytics_build_facts.libraries END,
			failure_category = CASE WHEN EXCLUDED.failure_category <> '' THEN EXCLUDED.failure_category ELSE analytics_build_facts.failure_category END,
			missing_header = CASE WHEN EXCLUDED.missing_header <> '' THEN EXCLUDED.missing_header ELSE analytics_build_facts.missing_header END,
			error_fingerprint = CASE WHEN EXCLUDED.error_fingerprint <> '' THEN EXCLUDED.error_fingerprint ELSE analytics_build_facts.error_fingerprint END,
			updated_at = NOW()
		RETURNING (xmax = 0)
	`, f.JobID, f.CreatedAt, f.FinishedAt, bjDay, bjHour, f.VisitorID, f.OwnerHash, string(f.TrafficClass),
		f.BaseFQBN, f.FullFQBN, f.ArchPool, f.CoreVersion, f.OptionsSummary, f.Status,
		f.NoCache, f.CacheHit, f.StandardLink, f.LinkMode, f.LinkReason, f.PCHClass,
		f.CompileMS, f.QueueMS, f.E2EMS, f.PrepareMS, f.GateMS, f.PublishMS,
		f.FirmwareSize, f.FlashBytes, f.RAMBytes, f.Libraries,
		f.FailureCategory, f.MissingHeader, f.ErrorFingerprint,
		f.Device.DeviceType, f.Device.OSFamily, f.Device.BrowserFamily, f.Channel, f.Backfilled, f.Stages).Scan(&wasNew)
	if err != nil {
		return err
	}

	if wasNew {
		// An immediate firmware fetch can commit before the worker publishes
		// the build fact. Replay only linked fields, never visitor counters.
		_, err = tx.Exec(ctx, `
			UPDATE analytics_build_facts b SET downloaded=e.downloads>0, download_count=e.downloads,
				flash_started=e.started, flash_succeeded=e.succeeded, flash_failed=e.failed
			FROM (
				SELECT count(*) FILTER (WHERE event_name='firmware_download' AND source='api') AS downloads,
					bool_or(event_name='flash_start') AS started, bool_or(event_name='flash_succeeded') AS succeeded,
					bool_or(event_name='flash_failed') AS failed
				FROM analytics_events WHERE job_id<>'' AND job_id=$1 AND owner_hash=$2
				HAVING count(*)>0
			) e WHERE b.job_id=$1`, f.JobID, f.OwnerHash)
		if err != nil {
			return err
		}
		okInc, failInc, cancelInc, hitInc, splitInc := 0, 0, 0, 0, 0
		switch f.Status {
		case "succeeded":
			okInc = 1
		case "failed":
			failInc = 1
		case "cancelled":
			cancelInc = 1
		}
		if f.CacheHit {
			hitInc = 1
		}
		if f.LinkMode == "split-link" {
			splitInc = 1
		}

		// Update visitor build counters + first_build_success_sec
		_, err = tx.Exec(ctx, `
			INSERT INTO analytics_visitors (
				visitor_id, traffic_class, first_seen_at, last_seen_at, first_seen_day, last_active_day,
				first_channel, device_type, os_family, browser_family,
				total_builds, total_success_builds, first_build_success_sec
			) VALUES ($1,$2,$3,$3,$4::date,$4::date,$5,$6,$7,$8,1,$9,$10)
			ON CONFLICT (visitor_id) DO UPDATE SET
				first_seen_at = LEAST(analytics_visitors.first_seen_at, EXCLUDED.first_seen_at),
				first_seen_day = LEAST(analytics_visitors.first_seen_day, EXCLUDED.first_seen_day),
				last_seen_at = GREATEST(analytics_visitors.last_seen_at, EXCLUDED.last_seen_at),
				total_builds = analytics_visitors.total_builds + 1,
				total_success_builds = analytics_visitors.total_success_builds + EXCLUDED.total_success_builds,
				first_build_success_sec = CASE
					WHEN analytics_visitors.first_build_success_sec IS NULL AND EXCLUDED.total_success_builds > 0
					THEN GREATEST(0, EXTRACT(EPOCH FROM (EXCLUDED.last_seen_at - LEAST(analytics_visitors.first_seen_at, EXCLUDED.first_seen_at)))::int)
					ELSE analytics_visitors.first_build_success_sec
				END,
				current_streak_days = CASE
					WHEN EXCLUDED.last_active_day = analytics_visitors.last_active_day THEN analytics_visitors.current_streak_days
					WHEN EXCLUDED.last_active_day = analytics_visitors.last_active_day + 1 THEN analytics_visitors.current_streak_days + 1
					WHEN EXCLUDED.last_active_day > analytics_visitors.last_active_day + 1 THEN 1
					ELSE analytics_visitors.current_streak_days
				END,
				max_streak_days = GREATEST(analytics_visitors.max_streak_days, CASE
					WHEN EXCLUDED.last_active_day = analytics_visitors.last_active_day + 1 THEN analytics_visitors.current_streak_days + 1
					ELSE analytics_visitors.current_streak_days
				END),
				last_active_day = GREATEST(analytics_visitors.last_active_day, EXCLUDED.last_active_day)
		`, f.VisitorID, string(f.TrafficClass), f.CreatedAt, bjDay, f.Channel,
			f.Device.DeviceType, f.Device.OSFamily, f.Device.BrowserFamily, okInc,
			func() *int {
				if okInc > 0 {
					z := 0
					return &z
				}
				return nil
			}())
		if err != nil {
			return err
		}

		// Update daily visitor activity
		_, err = tx.Exec(ctx, `
			INSERT INTO analytics_visitor_days (
				bj_day, visitor_id, traffic_class, channel, device_type, os_family, browser_family,
				builds, build_successes, build_failures
			) VALUES ($1::date,$2,$3,$4,$5,$6,$7,1,$8,$9)
			ON CONFLICT (bj_day, visitor_id) DO UPDATE SET
				traffic_class = CASE WHEN EXCLUDED.traffic_class IN ('admin_internal','ai_test','automated_test','warmup') THEN EXCLUDED.traffic_class ELSE analytics_visitor_days.traffic_class END,
				builds = analytics_visitor_days.builds + 1,
				build_successes = analytics_visitor_days.build_successes + EXCLUDED.build_successes,
				build_failures = analytics_visitor_days.build_failures + EXCLUDED.build_failures
		`, bjDay, f.VisitorID, string(f.TrafficClass), f.Channel,
			f.Device.DeviceType, f.Device.OSFamily, f.Device.BrowserFamily, okInc, failInc)
		if err != nil {
			return err
		}

		// Increment hourly rollup
		_, err = tx.Exec(ctx, `
			INSERT INTO analytics_hourly_rollups (
				bj_hour, traffic_class, builds, build_successes, build_failures, build_cancelled,
				cache_hits, split_links, total_compile_ms, total_queue_ms, total_e2e_ms, updated_at
			) VALUES ($1,$2,1,$3,$4,$5,$6,$7,$8,$9,$10,NOW())
			ON CONFLICT (bj_hour, traffic_class) DO UPDATE SET
				builds = analytics_hourly_rollups.builds + 1,
				build_successes = analytics_hourly_rollups.build_successes + EXCLUDED.build_successes,
				build_failures = analytics_hourly_rollups.build_failures + EXCLUDED.build_failures,
				build_cancelled = analytics_hourly_rollups.build_cancelled + EXCLUDED.build_cancelled,
				cache_hits = analytics_hourly_rollups.cache_hits + EXCLUDED.cache_hits,
				split_links = analytics_hourly_rollups.split_links + EXCLUDED.split_links,
				total_compile_ms = analytics_hourly_rollups.total_compile_ms + EXCLUDED.total_compile_ms,
				total_queue_ms = analytics_hourly_rollups.total_queue_ms + EXCLUDED.total_queue_ms,
				total_e2e_ms = analytics_hourly_rollups.total_e2e_ms + EXCLUDED.total_e2e_ms,
				updated_at = NOW()
		`, bjHour, string(f.TrafficClass), okInc, failInc, cancelInc, hitInc, splitInc,
			int64(f.CompileMS), int64(f.QueueMS), int64(f.E2EMS))
		if err != nil {
			return err
		}
	}

	return tx.Commit(ctx)
}

// WriteWorkerSampleSync durably persists a host/worker resource & cache sample.
func (s *Store) WriteWorkerSampleSync(ctx context.Context, ws WorkerSample) error {
	if s == nil || s.pool == nil {
		return nil
	}
	if ws.SampledAt.IsZero() {
		ws.SampledAt = time.Now().UTC()
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO analytics_worker_samples (
			sampled_at, bj_day, worker_id, cpu_pct, mem_pct, free_mib, disk_used_pct, shm_used_mb,
			slot_limit, slot_max, queue_depth, running_jobs, pg_ok, nats_ok,
			cache_total_bytes, cache_reclaimed_bytes, pressure_reason
		) VALUES ($1,$2::date,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)
	`, ws.SampledAt, BJDayString(ws.SampledAt), sanitizeTag(ws.WorkerID, 64),
		ws.CPUPct, ws.MemPct, ws.FreeMiB, ws.DiskUsedPct, ws.ShmUsedMB,
		ws.SlotLimit, ws.SlotMax, ws.QueueDepth, ws.RunningJobs, ws.PGOK, ws.NATSOK,
		ws.CacheTotalBytes, ws.CacheReclaimedBytes, sanitizeTag(ws.PressureReason, 80))
	return err
}

// RecordGCRun persists one acbe-gc or runtime cache sweep record.
func (s *Store) RecordGCRun(ctx context.Context, rec GCRunRecord) error {
	if s == nil || s.pool == nil {
		return nil
	}
	if rec.RanAt.IsZero() {
		rec.RanAt = time.Now().UTC()
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO analytics_gc_runs (
			ran_at, source, dry_run, jobs_deleted, cache_deleted, events_deleted, sessions_deleted,
			bytes_reclaimed, kept_bytes, duration_ms, notes
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
	`, rec.RanAt, sanitizeTag(rec.Source, 32), rec.DryRun, rec.JobsDeleted, rec.CacheDeleted,
		rec.EventsDeleted, rec.SessionsDeleted, rec.BytesReclaimed, rec.KeptBytes, rec.DurationMS,
		sanitizeTag(rec.Notes, 240))
	return err
}

// RecordSystemEvent persists notable worker/API system anomalies (OOM, cache corruption, lease recovery, drift).
func (s *Store) RecordSystemEvent(ctx context.Context, severity, component, code, summary string, details map[string]any) error {
	if s == nil || s.pool == nil {
		return nil
	}
	b, _ := json.Marshal(details)
	if len(b) == 0 {
		b = []byte(`{}`)
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO analytics_system_events (severity, component, event_code, summary, details)
		VALUES ($1,$2,$3,$4,$5::jsonb)
	`, sanitizeTag(severity, 16), sanitizeTag(component, 32), sanitizeTag(code, 48), sanitizeTag(summary, 240), string(b))
	return err
}

// TagBuildJobMeta attaches server-verified traffic_class/visitor/device/channel metadata to a build_jobs row
// right after CreateJob (best-effort, non-blocking to preserve existing CreateJob compatibility).
func (s *Store) TagBuildJobMeta(ctx context.Context, jobID string, tc TrafficClass, visitorID, channel string, dev DeviceInfo) error {
	if s == nil || s.pool == nil || jobID == "" {
		return nil
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE build_jobs SET
			traffic_class = $2,
			visitor_id = $3,
			request_channel = $4,
			request_device = $5,
			request_os = $6,
			request_browser = $7
		WHERE job_id = $1
	`, jobID, string(tc), sanitizeTag(visitorID, 64), sanitizeTag(channel, 32),
		sanitizeTag(dev.DeviceType, 24), sanitizeTag(dev.OSFamily, 24), sanitizeTag(dev.BrowserFamily, 24))
	return err
}

// JobAnalyticsMeta holds the server-tagged traffic/visitor/device metadata stored on build_jobs.
type JobAnalyticsMeta struct {
	TrafficClass TrafficClass
	VisitorID    string
	Channel      string
	Device       DeviceInfo
}

// LookupJobAnalyticsMeta reads server-tagged attribution/device metadata for a build job.
func (s *Store) LookupJobAnalyticsMeta(ctx context.Context, jobID string) JobAnalyticsMeta {
	meta := JobAnalyticsMeta{
		TrafficClass: TrafficExternal,
		Channel:      "unknown",
		Device:       DeviceInfo{DeviceType: "unknown", OSFamily: "unknown", BrowserFamily: "unknown"},
	}
	if s == nil || s.pool == nil || jobID == "" {
		return meta
	}
	var tc string
	if err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(traffic_class, 'external'), COALESCE(visitor_id, ''),
		       COALESCE(request_channel, 'unknown'), COALESCE(request_device, 'unknown'),
		       COALESCE(request_os, 'unknown'), COALESCE(request_browser, 'unknown')
		FROM build_jobs WHERE job_id = $1
	`, jobID).Scan(&tc, &meta.VisitorID, &meta.Channel, &meta.Device.DeviceType, &meta.Device.OSFamily, &meta.Device.BrowserFamily); err == nil && tc != "" {
		meta.TrafficClass = TrafficClass(tc)
	}
	return meta
}

// TagSurveyTrafficClass tags a newly submitted studio_survey row with server-classified traffic_class.
func (s *Store) TagSurveyTrafficClass(ctx context.Context, respondentKey string, tc TrafficClass) error {
	if s == nil || s.pool == nil || respondentKey == "" {
		return nil
	}
	_, err := s.pool.Exec(ctx, `UPDATE studio_survey SET traffic_class = $2 WHERE respondent_key = $1`, respondentKey, string(tc))
	return err
}

// TagLibraryRequestMeta tags a newly submitted library_requests row with normalized_key and traffic_class.
func (s *Store) TagLibraryRequestMeta(ctx context.Context, id int64, normKey string, tc TrafficClass) error {
	if s == nil || s.pool == nil || id <= 0 {
		return nil
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE library_requests SET normalized_key = $2, traffic_class = $3, updated_at = NOW() WHERE id = $1
	`, id, sanitizeTag(normKey, 64), string(tc))
	return err
}

// Secret returns a copy of the signing secret used to sign/verify internal marker cookies.
func (s *Store) Secret() []byte {
	if s == nil {
		return nil
	}
	return append([]byte(nil), s.secret...)
}

// BackfillFromBuildJobs idempotently migrates all terminal build_jobs not yet in analytics_build_facts,
// safely tagging pre-upgrade rows as historical_uncertain (never fabricating real vs test from no_cache!).
// Safe to run repeatedly — zero duplicate counting guaranteed.
func (s *Store) BackfillFromBuildJobs(ctx context.Context, markUncertainBefore time.Time) (BackfillSummary, error) {
	var sum BackfillSummary
	if s == nil || s.pool == nil {
		return sum, nil
	}

	rows, err := s.pool.Query(ctx, `
		SELECT j.job_id, j.owner_id, j.request_hash, j.base_fqbn, j.full_fqbn, j.arch_pool, j.core_version,
		       j.board_options, j.source_files, j.no_cache, j.standard_link, j.link_mode, j.status,
		       j.cache_hit, j.firmware_size, j.flash_bytes, j.ram_bytes, j.compile_ms,
		       j.log_tail, j.error_message, j.created_at, j.started_at, j.finished_at,
		       COALESCE(j.traffic_class, 'external'), COALESCE(j.visitor_id, ''),
		       COALESCE(j.request_channel, 'unknown'), COALESCE(j.request_device, 'unknown'),
		       COALESCE(j.request_os, 'unknown'), COALESCE(j.request_browser, 'unknown'),
		       EXISTS(SELECT 1 FROM analytics_build_facts f WHERE f.job_id = j.job_id) AS already_synced
		FROM build_jobs j
		WHERE j.status IN ('succeeded', 'failed', 'cancelled')
		ORDER BY j.created_at ASC
	`)
	if err != nil {
		return sum, fmt.Errorf("backfill scan build_jobs: %w", err)
	}
	defer rows.Close()

	touchedDays := map[string]bool{}
	type pendingRow struct {
		fact BuildFact
	}
	var toInsert []pendingRow

	for rows.Next() {
		sum.ScannedJobs++
		var jobID, ownerID, reqHash, baseFQBN, fullFQBN, archPool, coreVer, linkMode, status string
		var optsJSON, filesJSON []byte
		var noCache, stdLink, cacheHit, alreadySynced bool
		var fwSize, flashB, ramB, compileMS int64
		var logTail, errMsg string
		var createdAt time.Time
		var startedAt, finishedAt *time.Time
		var rawTC, rawVID, rawCh, rawDev, rawOS, rawBr string

		if err := rows.Scan(
			&jobID, &ownerID, &reqHash, &baseFQBN, &fullFQBN, &archPool, &coreVer,
			&optsJSON, &filesJSON, &noCache, &stdLink, &linkMode, &status,
			&cacheHit, &fwSize, &flashB, &ramB, &compileMS,
			&logTail, &errMsg, &createdAt, &startedAt, &finishedAt,
			&rawTC, &rawVID, &rawCh, &rawDev, &rawOS, &rawBr, &alreadySynced,
		); err != nil {
			return sum, err
		}

		dayStr := BJDayString(createdAt)
		if sum.EarliestDay == "" || dayStr < sum.EarliestDay {
			sum.EarliestDay = dayStr
		}
		if sum.LatestDay == "" || dayStr > sum.LatestDay {
			sum.LatestDay = dayStr
		}

		if alreadySynced {
			sum.SkippedExisting++
			continue
		}

		var opts map[string]string
		_ = json.Unmarshal(optsJSON, &opts)
		var files map[string]string
		_ = json.Unmarshal(filesJSON, &files)

		var queueMS, e2eMS int
		if startedAt != nil && startedAt.After(createdAt) {
			queueMS = int(startedAt.Sub(createdAt).Milliseconds())
		}
		if finishedAt != nil && finishedAt.After(createdAt) {
			e2eMS = int(finishedAt.Sub(createdAt).Milliseconds())
		}

		tc := TrafficClass(rawTC)
		isBackfillHistorical := !markUncertainBefore.IsZero() && createdAt.Before(markUncertainBefore) && rawVID == ""
		if isBackfillHistorical {
			// Strictly obey Section II & V: historical pre-upgrade traffic without server classification
			// MUST be marked historical_uncertain (never force no_cache=true into test traffic!).
			tc = TrafficHistoricalUncertain
		} else if tc == "" {
			tc = TrafficExternal
		}

		ownerHash := HashOwner(s.secret, ownerID)
		vid := SanitizeVisitorID(rawVID)
		if vid == "" && ownerHash != "" {
			if isBackfillHistorical {
				vid = "hist_" + ownerHash[:24]
			} else {
				vid = "own_" + ownerHash[:24]
			}
		}

		lm := linkMode
		if cacheHit {
			lm = "cache"
		} else if lm == "" {
			lm = "standard"
		}

		var failCat, missHdr, errFP string
		if status == "failed" {
			diag := ClassifyBuildFailure(baseFQBN, coreVer, errMsg, logTail, reqHash)
			failCat = diag.Category
			missHdr = diag.MissingHeader
			errFP = diag.Fingerprint
		}

		libs := ExtractLibrariesFromSourcesOrLogs(files, logTail)
		toInsert = append(toInsert, pendingRow{
			fact: BuildFact{
				JobID:            jobID,
				CreatedAt:        createdAt,
				FinishedAt:       finishedAt,
				VisitorID:        vid,
				OwnerHash:        ownerHash,
				TrafficClass:     tc,
				BaseFQBN:         baseFQBN,
				FullFQBN:         fullFQBN,
				ArchPool:         archPool,
				CoreVersion:      coreVer,
				OptionsSummary:   FormatOptionsSummary(opts),
				Status:           status,
				NoCache:          noCache,
				CacheHit:         cacheHit,
				StandardLink:     stdLink,
				LinkMode:         lm,
				CompileMS:        int(compileMS),
				QueueMS:          queueMS,
				E2EMS:            e2eMS,
				FirmwareSize:     int(fwSize),
				FlashBytes:       int(flashB),
				RAMBytes:         int(ramB),
				Libraries:        libs,
				FailureCategory:  failCat,
				MissingHeader:    missHdr,
				ErrorFingerprint: errFP,
				Device:           DeviceInfo{DeviceType: rawDev, OSFamily: rawOS, BrowserFamily: rawBr},
				Channel:          rawCh,
				Backfilled:       isBackfillHistorical,
			},
		})
		touchedDays[dayStr] = true
	}
	if err := rows.Err(); err != nil {
		return sum, err
	}
	rows.Close()

	for _, item := range toInsert {
		if err := s.UpsertBuildFactSync(ctx, item.fact); err != nil {
			return sum, fmt.Errorf("backfill insert %s: %w", item.fact.JobID, err)
		}
		sum.InsertedFacts++
	}

	// Normalize any legacy library_requests & tag pre-upgrade studio_survey cleanly
	if tag, err := s.pool.Exec(ctx, `
		UPDATE library_requests
		SET normalized_key = lower(regexp_replace(trim(library_name), '[^a-zA-Z0-9]+', '', 'g'))
		WHERE normalized_key = ''
	`); err == nil {
		sum.UpdatedLibReqs = tag.RowsAffected()
	}
	if !markUncertainBefore.IsZero() {
		if tag, err := s.pool.Exec(ctx, `
			UPDATE studio_survey
			SET traffic_class = 'historical_uncertain'
			WHERE created_at < $1 AND traffic_class = 'external'
		`, markUncertainBefore); err == nil {
			sum.UpdatedSurveys = tag.RowsAffected()
		}
	}

	// Refresh daily rollups for all touched days (plus today)
	touchedDays[BJDayString(time.Now())] = true
	daysList := make([]string, 0, len(touchedDays))
	for d := range touchedDays {
		daysList = append(daysList, d)
	}
	for _, d := range daysList {
		if err := s.RefreshDailyRollup(ctx, d); err != nil {
			log.Printf("[analytics] refresh daily rollup %s: %v", d, err)
		} else {
			sum.RollupDaysRefreshed++
		}
	}

	// Record backfill metadata
	_, _ = s.pool.Exec(ctx, `
		INSERT INTO analytics_meta (key, value, updated_at) VALUES
		('historical_backfill_at', to_char(NOW() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), NOW()),
		('historical_backfill_jobs', $1, NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
	`, fmt.Sprintf("%d", sum.ScannedJobs))

	s.InvalidateCache()
	return sum, nil
}

// RefreshDailyRollup recomputes exact daily summary metrics for a given Beijing date YYYY-MM-DD
// across every active traffic_class (handling late-arriving events idempotently).
func (s *Store) RefreshDailyRollup(ctx context.Context, bjDay string) error {
	if s == nil || s.pool == nil || bjDay == "" {
		return nil
	}
	_, err := s.pool.Exec(ctx, `
		WITH classes AS (
			SELECT DISTINCT traffic_class FROM analytics_visitor_days WHERE bj_day = $1::date
			UNION
			SELECT DISTINCT traffic_class FROM analytics_build_facts WHERE bj_day = $1::date
			UNION
			SELECT DISTINCT traffic_class FROM studio_survey WHERE (created_at AT TIME ZONE 'Asia/Shanghai')::date = $1::date
			UNION
			SELECT DISTINCT traffic_class FROM library_requests WHERE (created_at AT TIME ZONE 'Asia/Shanghai')::date = $1::date
		),
		vis AS (
			SELECT vd.traffic_class,
			       COUNT(DISTINCT vd.visitor_id)::int AS uv,
			       COALESCE(SUM(vd.pageviews), 0)::int AS pageviews,
			       COALESCE(SUM(vd.sessions), 0)::int AS sessions,
			       COUNT(DISTINCT vd.visitor_id) FILTER (WHERE v.first_seen_day = $1::date)::int AS new_visitors,
			       COUNT(DISTINCT vd.visitor_id) FILTER (WHERE v.first_seen_day < $1::date)::int AS returning_visitors,
			       COUNT(DISTINCT vd.visitor_id) FILTER (WHERE vd.builds > 0)::int AS active_builders,
			       COALESCE(SUM(vd.downloads), 0)::int AS downloads,
			       COALESCE(SUM(vd.flash_starts), 0)::int AS flash_starts,
			       COALESCE(SUM(vd.flash_successes), 0)::int AS flash_successes,
			       COALESCE(SUM(vd.flash_failures), 0)::int AS flash_failures
			FROM analytics_visitor_days vd
			LEFT JOIN analytics_visitors v ON v.visitor_id = vd.visitor_id
			WHERE vd.bj_day = $1::date
			GROUP BY vd.traffic_class
		),
		bld AS (
			SELECT traffic_class,
			       COUNT(*)::int AS builds,
			       COUNT(*) FILTER (WHERE status = 'succeeded')::int AS build_successes,
			       COUNT(*) FILTER (WHERE status = 'failed')::int AS build_failures,
			       COUNT(*) FILTER (WHERE status = 'cancelled')::int AS build_cancelled,
			       COUNT(*) FILTER (WHERE cache_hit)::int AS cache_hits,
			       COUNT(*) FILTER (WHERE link_mode = 'split-link' AND status = 'succeeded' AND NOT cache_hit)::int AS split_links,
			       COALESCE(SUM(compile_ms), 0)::bigint AS total_compile_ms,
			       COALESCE(percentile_cont(0.50) WITHIN GROUP (ORDER BY compile_ms) FILTER (WHERE status = 'succeeded' AND NOT cache_hit), 0)::int AS p50_compile_ms,
			       COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY compile_ms) FILTER (WHERE status = 'succeeded' AND NOT cache_hit), 0)::int AS p95_compile_ms,
			       COALESCE(percentile_cont(0.99) WITHIN GROUP (ORDER BY compile_ms) FILTER (WHERE status = 'succeeded' AND NOT cache_hit), 0)::int AS p99_compile_ms,
			       COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY queue_ms) FILTER (WHERE status = 'succeeded'), 0)::int AS p95_queue_ms,
			       COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY e2e_ms) FILTER (WHERE status = 'succeeded'), 0)::int AS p95_e2e_ms
			FROM analytics_build_facts
			WHERE bj_day = $1::date
			GROUP BY traffic_class
		),
		srv AS (
			SELECT traffic_class, COUNT(*)::int AS cnt
			FROM studio_survey
			WHERE (created_at AT TIME ZONE 'Asia/Shanghai')::date = $1::date
			GROUP BY traffic_class
		),
		req AS (
			SELECT traffic_class, COUNT(*)::int AS cnt
			FROM library_requests
			WHERE (created_at AT TIME ZONE 'Asia/Shanghai')::date = $1::date
			GROUP BY traffic_class
		)
		INSERT INTO analytics_daily_rollups (
			bj_day, traffic_class, uv, pageviews, sessions, new_visitors, returning_visitors, active_builders,
			builds, build_successes, build_failures, build_cancelled, cache_hits, split_links,
			downloads, flash_starts, flash_successes, flash_failures,
			total_compile_ms, p50_compile_ms, p95_compile_ms, p99_compile_ms, p95_queue_ms, p95_e2e_ms,
			survey_count, lib_request_count, updated_at
		)
		SELECT
			$1::date, c.traffic_class,
			COALESCE(v.uv, 0), COALESCE(v.pageviews, 0), COALESCE(v.sessions, 0),
			COALESCE(v.new_visitors, 0), COALESCE(v.returning_visitors, 0), COALESCE(v.active_builders, 0),
			COALESCE(b.builds, 0), COALESCE(b.build_successes, 0), COALESCE(b.build_failures, 0), COALESCE(b.build_cancelled, 0),
			COALESCE(b.cache_hits, 0), COALESCE(b.split_links, 0),
			COALESCE(v.downloads, 0), COALESCE(v.flash_starts, 0), COALESCE(v.flash_successes, 0), COALESCE(v.flash_failures, 0),
			COALESCE(b.total_compile_ms, 0), COALESCE(b.p50_compile_ms, 0), COALESCE(b.p95_compile_ms, 0), COALESCE(b.p99_compile_ms, 0),
			COALESCE(b.p95_queue_ms, 0), COALESCE(b.p95_e2e_ms, 0),
			COALESCE(s.cnt, 0), COALESCE(r.cnt, 0), NOW()
		FROM classes c
		LEFT JOIN vis v ON v.traffic_class = c.traffic_class
		LEFT JOIN bld b ON b.traffic_class = c.traffic_class
		LEFT JOIN srv s ON s.traffic_class = c.traffic_class
		LEFT JOIN req r ON r.traffic_class = c.traffic_class
		ON CONFLICT (bj_day, traffic_class) DO UPDATE SET
			uv = EXCLUDED.uv,
			pageviews = EXCLUDED.pageviews,
			sessions = EXCLUDED.sessions,
			new_visitors = EXCLUDED.new_visitors,
			returning_visitors = EXCLUDED.returning_visitors,
			active_builders = EXCLUDED.active_builders,
			builds = EXCLUDED.builds,
			build_successes = EXCLUDED.build_successes,
			build_failures = EXCLUDED.build_failures,
			build_cancelled = EXCLUDED.build_cancelled,
			cache_hits = EXCLUDED.cache_hits,
			split_links = EXCLUDED.split_links,
			downloads = EXCLUDED.downloads,
			flash_starts = EXCLUDED.flash_starts,
			flash_successes = EXCLUDED.flash_successes,
			flash_failures = EXCLUDED.flash_failures,
			total_compile_ms = EXCLUDED.total_compile_ms,
			p50_compile_ms = EXCLUDED.p50_compile_ms,
			p95_compile_ms = EXCLUDED.p95_compile_ms,
			p99_compile_ms = EXCLUDED.p99_compile_ms,
			p95_queue_ms = EXCLUDED.p95_queue_ms,
			p95_e2e_ms = EXCLUDED.p95_e2e_ms,
			survey_count = EXCLUDED.survey_count,
			lib_request_count = EXCLUDED.lib_request_count,
			updated_at = NOW()
	`, bjDay)
	return err
}

// PruneRawTelemetry removes expired limited-retention raw events/sessions/worker samples
// while preserving permanent de-identified summaries, build facts, visitors, and visitor_days.
func (s *Store) PruneRawTelemetry(ctx context.Context, rawEventTTL, rawSessionTTL, workerSampleTTL time.Duration, dryRun bool) (eventsDel, sessionsDel, samplesDel int64, err error) {
	if s == nil || s.pool == nil {
		return 0, 0, 0, nil
	}
	now := time.Now().UTC()
	if rawEventTTL > 0 {
		cutoff := now.Add(-rawEventTTL)
		if dryRun {
			err = s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM analytics_events WHERE occurred_at < $1`, cutoff).Scan(&eventsDel)
		} else {
			tag, e := s.pool.Exec(ctx, `DELETE FROM analytics_events WHERE occurred_at < $1`, cutoff)
			err = e
			if e == nil {
				eventsDel = tag.RowsAffected()
			}
		}
		if err != nil {
			return
		}
	}
	if rawSessionTTL > 0 {
		cutoff := now.Add(-rawSessionTTL)
		if dryRun {
			err = s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM analytics_sessions WHERE last_event_at < $1`, cutoff).Scan(&sessionsDel)
		} else {
			tag, e := s.pool.Exec(ctx, `DELETE FROM analytics_sessions WHERE last_event_at < $1`, cutoff)
			err = e
			if e == nil {
				sessionsDel = tag.RowsAffected()
			}
		}
		if err != nil {
			return
		}
	}
	if workerSampleTTL > 0 {
		cutoff := now.Add(-workerSampleTTL)
		if dryRun {
			err = s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM analytics_worker_samples WHERE sampled_at < $1`, cutoff).Scan(&samplesDel)
		} else {
			tag, e := s.pool.Exec(ctx, `DELETE FROM analytics_worker_samples WHERE sampled_at < $1`, cutoff)
			err = e
			if e == nil {
				samplesDel = tag.RowsAffected()
			}
		}
	}
	return
}

// GetMeta returns key-value tracking metadata (e.g. analytics_started_at, historical_backfill_at).
func (s *Store) GetMeta(ctx context.Context) map[string]string {
	out := map[string]string{}
	if s == nil || s.pool == nil {
		return out
	}
	rows, err := s.pool.Query(ctx, `SELECT key, value FROM analytics_meta`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if rows.Scan(&k, &v) == nil {
			out[k] = v
		}
	}
	return out
}
