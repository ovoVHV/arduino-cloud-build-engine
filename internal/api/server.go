package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/analytics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/metrics"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/shares"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

const maxSubmitBodyBytes = 2 * 1024 * 1024 // 2 MiB hard JSON body limit

// Config wires dependencies into the stateless Control Plane API server.
// Notice: zero compiler Runner or arduino-cli dependency lives inside the API process.
type Config struct {
	Repo                   jobs.Repository
	Broker                 queue.Broker
	Storage                storage.Store
	Shares                 *shares.Store // only available with a persistent database
	BoMStore               *bom.Store // optional local BoM store; falls back to Storage(BoMObjectKey)
	Metrics                *metrics.Registry
	Analytics              *analytics.Store // optional durable product analytics store (non-blocking)
	SpoolDir               string
	SSEPollInterval        time.Duration
	SSEKeepalive           time.Duration
	CORSOrigin             string              // e.g. "*" or "https://ide.example.com" (empty disables CORS headers)
	MaxQueueDepth          int                 // backpressure limit on total queued jobs (defaults to 500; <0 disables)
	LibrariesDir           string              // optional read-only user/libraries directory for GET /v1/libraries
	WebHandler             http.Handler        // optional embedded Web IDE handler served at /
	SessionSecret          string              // HMAC-SHA256 secret signing browser acbe_sid cookies (random if empty)
	SessionTTL             time.Duration       // server-enforced lifetime of signed acbe_sid cookies (defaults to 7d)
	APIKeys                []APIKeyEntry       // optional API keys mapping credentials -> tenant/admin principals
	RequireAuth            bool                // when true, require a valid API key on /v1/* and /metrics
	TrustProxy             bool                // honor X-Forwarded-For / X-Real-IP when RemoteAddr is loopback/private
	RateLimitPerOwnerRPM   int                 // per-owner submit rate limit (requests/min; <=0 disables)
	RateLimitPerOwnerBurst int                 // per-owner submit burst
	RateLimitPerIPRPM      int                 // per-IP submit flood ceiling (requests/min; <=0 disables)
	RateLimitPerIPBurst    int                 // per-IP submit burst
	MaxActivePerOwner      int                 // max concurrent queued+running jobs per guest session (<=0 disables)
	MaxActivePerTenant     int                 // max concurrent queued+running jobs per API-key tenant (<=0 disables)
	ESP32CoreVersions      []boards.CoreOption // defaults to the SDK installed by prepare-worker-env.sh
	EnableSTM32            bool                // expose only after provisioning a dedicated STM32 worker
	EnableAVR32U4          bool                // requires both 32U4 profiles on every AVR worker
	EnableExtended         bool
	EnableModels           bool // requires model profiles on AVR and both ESP32 pools
}

// Server serves the official Phase-3A Control Plane REST, SSE, Firmware, BoM, and Prometheus API.
type Server struct {
	cfg                 Config
	mux                 *http.ServeMux
	libs                *libraryCatalog
	sessionKey          []byte
	sessionTTL          time.Duration
	nowFunc             func() time.Time
	apiKeys             []APIKeyEntry
	ownerLimiter        *rateLimiter
	ipLimiter           *rateLimiter
	libReqOwnerLimiter  *rateLimiter
	libReqIPLimiter     *rateLimiter
	surveyIPLimiter     *rateLimiter
	shareCreateLimiter  *rateLimiter
	shareReadLimiter    *rateLimiter
	shareSlots          chan struct{}
	telemetryIPLimiter  *rateLimiter
	telemetryVisLimiter *rateLimiter
	esp32Cores          []boards.CoreOption
	esp32CoreAllow      map[string]bool
	defaultESP32Core    string

	firmwareSmallBuffers firmwareBufferPool
	firmwareLargeBuffers firmwareBufferPool
	firmwareFullBuffers  firmwareBufferPool
	firmwareGzipCache    firmwareGzipCache

	qStatsMu sync.Mutex
	qStatsAt time.Time
	qStats   map[boards.ArchPool]jobs.PoolQueueStats
	queueHub *queueStreamHub
}

// Close stops background broadcast goroutines and closes active SSE stream subscribers cleanly.
func (s *Server) Close() {
	if s.queueHub != nil {
		s.queueHub.Close()
	}
	if s.cfg.Analytics != nil {
		s.cfg.Analytics.Close()
	}
}

func (s *Server) cachedQueueStats(ctx context.Context) map[boards.ArchPool]jobs.PoolQueueStats {
	obs, ok := s.cfg.Repo.(jobs.QueueObserver)
	if !ok {
		return nil
	}
	s.qStatsMu.Lock()
	if s.qStats != nil && time.Since(s.qStatsAt) < time.Second {
		cp := make(map[boards.ArchPool]jobs.PoolQueueStats, len(s.qStats))
		for k, v := range s.qStats {
			cp[k] = v
		}
		s.qStatsMu.Unlock()
		return cp
	}
	s.qStatsMu.Unlock()

	fresh, err := obs.QueueStats(ctx)
	if err != nil {
		return nil
	}
	s.qStatsMu.Lock()
	s.qStats = fresh
	s.qStatsAt = time.Now()
	cp := make(map[boards.ArchPool]jobs.PoolQueueStats, len(fresh))
	for k, v := range fresh {
		cp[k] = v
	}
	s.qStatsMu.Unlock()
	return cp
}

type sseQueueSnapshot struct {
	Position       int    `json:"position"`
	Ahead          int    `json:"ahead"`
	Pool           string `json:"pool"`
	PoolQueued     int    `json:"pool_queued"`
	PoolRunning    int    `json:"pool_running"`
	AVRQueued      int    `json:"avr_queued"`
	RISCVQueued    int    `json:"riscv_queued"`
	XtensaQueued   int    `json:"xtensa_queued"`
	ExtendedQueued int    `json:"extended_queued,omitempty"`
	STM32Queued    int    `json:"stm32_queued,omitempty"`
	TotalQueued    int    `json:"total_queued"`
	TotalRunning   int    `json:"total_running"`
	ETASec         int    `json:"eta_sec"`
}

func estimateQueueWaitSec(pool boards.ArchPool, ahead int, stats map[boards.ArchPool]jobs.PoolQueueStats) int {
	if ahead < 0 {
		ahead = 0
	}
	avrQ := stats[boards.PoolAVR].Queued
	rvQ := stats[boards.PoolESP32RISCV].Queued
	totalRun := stats[boards.PoolAVR].Running + stats[boards.PoolESP32RISCV].Running + stats[boards.PoolESP32Xtensa].Running
	slots := float64(totalRun)
	if slots < 4 {
		slots = 4
	}
	const (
		wAVR    = 1.6
		wRISCV  = 5.5
		wXtensa = 6.5
	)
	var work float64
	switch pool {
	case boards.PoolAVR:
		work = float64(ahead)*wAVR + 1.5
	case boards.PoolSTM32, boards.PoolExtended:
		return 0 // Separate worker; no calibrated ETA yet.
	case boards.PoolESP32RISCV:
		work = float64(avrQ)*wAVR + float64(ahead)*wRISCV + 3.0
	default:
		work = float64(avrQ)*wAVR + float64(rvQ)*wRISCV + float64(ahead)*wXtensa + 4.0
	}
	sec := int(work/slots + 0.5)
	if sec < 1 {
		sec = 1
	}
	return sec
}

func NewServer(cfg Config) (*Server, error) {
	if cfg.Repo == nil {
		return nil, errors.New("api: Repo is required")
	}
	if cfg.Broker == nil {
		return nil, errors.New("api: Broker is required")
	}
	if cfg.Storage == nil {
		return nil, errors.New("api: Storage is required")
	}
	if cfg.Metrics == nil {
		cfg.Metrics = metrics.NewRegistry()
	}
	if cfg.SSEPollInterval <= 0 {
		cfg.SSEPollInterval = 250 * time.Millisecond
	}
	if cfg.SSEKeepalive <= 0 {
		cfg.SSEKeepalive = 15 * time.Second
	}
	if cfg.MaxQueueDepth == 0 {
		cfg.MaxQueueDepth = 500
	}
	if cfg.MaxQueueDepth > 0 || cfg.MaxActivePerOwner > 0 || cfg.MaxActivePerTenant > 0 {
		if _, ok := cfg.Repo.(jobs.AdmissionStore); !ok {
			return nil, errors.New("api: configured admission limits require a repository implementing jobs.AdmissionStore")
		}
	}

	sessionKey := []byte(strings.TrimSpace(cfg.SessionSecret))
	if len(sessionKey) == 0 {
		sessionKey = []byte(randomHexBytes(32))
	}
	sessionTTL := cfg.SessionTTL
	if sessionTTL <= 0 {
		sessionTTL = defaultSessionTTL
	}
	esp32Cores := append([]boards.CoreOption(nil), cfg.ESP32CoreVersions...)
	if len(esp32Cores) == 0 {
		esp32Cores, _ = boards.ParseESP32CoreVersions(boards.DefaultESP32Core)
	}
	esp32CoreAllow := make(map[string]bool, len(esp32Cores))
	defaultESP32Core := ""
	for i := range esp32Cores {
		v := strings.TrimSpace(esp32Cores[i].Version)
		if !boards.IsValidCoreVersion(v) {
			return nil, fmt.Errorf("api: invalid ESP32 core version %q", esp32Cores[i].Version)
		}
		esp32Cores[i].Version = v
		esp32CoreAllow[v] = true
		if esp32Cores[i].IsDefault && defaultESP32Core == "" {
			defaultESP32Core = v
		}
	}
	if len(esp32Cores) > 0 && defaultESP32Core == "" {
		defaultESP32Core = esp32Cores[0].Version
		esp32Cores[0].IsDefault = true
	}

	s := &Server{
		cfg:                 cfg,
		mux:                 http.NewServeMux(),
		libs:                newLibraryCatalog(cfg.LibrariesDir),
		sessionKey:          sessionKey,
		sessionTTL:          sessionTTL,
		nowFunc:             time.Now,
		apiKeys:             append([]APIKeyEntry(nil), cfg.APIKeys...),
		ownerLimiter:        newRateLimiter(cfg.RateLimitPerOwnerRPM, cfg.RateLimitPerOwnerBurst),
		ipLimiter:           newRateLimiter(cfg.RateLimitPerIPRPM, cfg.RateLimitPerIPBurst),
		libReqOwnerLimiter:  newRateLimiter(2, 5),
		libReqIPLimiter:     newRateLimiter(6, 15),
		surveyIPLimiter:     newRateLimiter(30, 60),
		shareCreateLimiter:  newRateLimiter(6, 10),
		shareReadLimiter:    newRateLimiter(120, 80),
		shareSlots:          make(chan struct{}, 2),
		telemetryIPLimiter:  newRateLimiter(120, 60),
		telemetryVisLimiter: newRateLimiter(60, 30),
		esp32Cores:          esp32Cores,
		esp32CoreAllow:      esp32CoreAllow,
		defaultESP32Core:    defaultESP32Core,
	}
	s.queueHub = newQueueStreamHub(s, defaultQueueHubPoll)
	s.mux.HandleFunc("/healthz", s.handleHealth)
	s.mux.HandleFunc("/readyz", s.handleReady)
	s.mux.Handle("/metrics", cfg.Metrics.Handler())
	s.mux.HandleFunc("/v1/boards", s.handleListBoards)
	s.mux.HandleFunc("/v1/queue/status", s.handleQueueStatus)
	s.mux.HandleFunc("/v1/queue/stream", s.handleQueueStreamSSE)
	s.mux.HandleFunc("/v1/libraries", s.handleListLibraries)
	s.mux.HandleFunc("/v1/library-requests", s.handleLibraryRequests)
	s.mux.HandleFunc("/v1/survey", s.handleSurvey)
	s.mux.HandleFunc("/v1/shares", s.handleShare)
	s.mux.HandleFunc("/v1/shares/open", s.handleShare)
	s.mux.HandleFunc("/v1/shares/revoke", s.handleShare)
	s.mux.HandleFunc("/v1/telemetry", s.handleTelemetry)
	s.mux.HandleFunc("/v1/ai-session", s.handleAISession)
	s.mux.HandleFunc("/v1/jobs", s.handleJobsCollection)
	s.mux.HandleFunc("/v1/jobs/", s.handleJobSubroutes)
	s.mux.HandleFunc("/v1/bom/", s.handleGetBoM)
	s.mux.HandleFunc("/v1/", func(w http.ResponseWriter, r *http.Request) {
		writeJSONError(w, http.StatusNotFound, "unknown api route")
	})
	if cfg.WebHandler != nil {
		s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/" || r.URL.Path == "/index.html" {
				s.ensureBrowserSessionCookie(w, r)
				s.ensureVisitorCookie(w, r, true)
			}
			cfg.WebHandler.ServeHTTP(w, r)
		})
	}
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.cfg.CORSOrigin != "" {
		w.Header().Set("Access-Control-Allow-Origin", s.cfg.CORSOrigin)
		if s.cfg.CORSOrigin != "*" {
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Add("Vary", "Origin")
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, HEAD, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Idempotency-Key, Last-Event-ID, Authorization, X-API-Key")
		w.Header().Set("Access-Control-Expose-Headers", "X-Firmware-SHA256, X-Build-Hash, X-Environment-Digest, X-Core-Version, X-Cache-Hit, X-Flash-Offset, X-Firmware-Ext, X-Uncompressed-Length, X-BoM-Schema-Version, X-BoM-Manifest-SHA256, Content-Disposition, Content-Length")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	if s.cfg.RequireAuth && requiresStrictAPIAuth(r.URL.Path) {
		if _, ok := s.resolvePrincipal(w, r, false); !ok {
			return
		}
	}
	s.mux.ServeHTTP(w, r)
}

func requiresStrictAPIAuth(path string) bool {
	switch path {
	case "/healthz", "/readyz":
		return false
	case "/metrics", "/v1":
		return true
	default:
		return strings.HasPrefix(path, "/v1/")
	}
}

func (s *Server) handleListBoards(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	s.ensureBrowserSessionCookie(w, r)
	var poolStats map[boards.ArchPool]jobs.PoolQueueStats
	if obs, ok := s.cfg.Repo.(jobs.QueueObserver); ok {
		poolStats, _ = obs.QueueStats(r.Context())
	}
	type boardEntry struct {
		BaseFQBN           string                             `json:"base_fqbn"`
		DisplayName        string                             `json:"display_name"`
		ArchPool           boards.ArchPool                    `json:"arch_pool"`
		Chip               string                             `json:"chip"`
		FirmwareExt        string                             `json:"firmware_ext"`
		FlashOffset        string                             `json:"flash_offset,omitempty"`
		DefaultCoreVersion string                             `json:"default_core_version,omitempty"`
		CoreVersions       []boards.CoreOption                `json:"core_versions,omitempty"`
		Queue              jobs.PoolQueueStats                `json:"queue"`
		Options            []boards.OptionMenuSpec            `json:"options,omitempty"`
		OptionsByCore      map[string][]boards.OptionMenuSpec `json:"options_by_core,omitempty"`
		Presets            []boards.OptionPreset              `json:"presets,omitempty"`
	}
	fqbns := boards.DefaultFQBNs()
	// Older IDE tabs route every unknown AVR to the Uno bootloader.
	w.Header().Add("Vary", "X-ACBE-AVR32U4")
	if s.cfg.EnableAVR32U4 && r.Header.Get("X-ACBE-AVR32U4") == "download" {
		fqbns = append(fqbns, boards.Leonardo, boards.Micro)
	}
	w.Header().Add("Vary", "X-ACBE-Board-Models")
	if s.cfg.EnableModels && r.Header.Get("X-ACBE-Board-Models") == "download" {
		for _, id := range boards.SupportedFQBNs() {
			if boards.IsModelBoard(id) {
				fqbns = append(fqbns, id)
			}
		}
	}
	if s.cfg.EnableSTM32 {
		fqbns = append(fqbns, boards.BluePillF103C8)
	}
	w.Header().Add("Vary", "X-ACBE-Extended")
	if s.cfg.EnableExtended && r.Header.Get("X-ACBE-Extended") == "flash-v1" {
		for _, id := range boards.SupportedFQBNs() {
			if _, ok := boards.ExtendedPlatform(id); ok {
				fqbns = append(fqbns, id)
			}
		}
	}
	out := make([]boardEntry, 0, len(fqbns))
	for _, f := range fqbns {
		spec, _ := boards.Lookup(f)
		offset := ""
		if spec.Ext == ".merged.bin" {
			offset = "0x0"
		}
		var coreOpts []boards.CoreOption
		defaultCore := ""
		if p, ok := boards.ExtendedPlatform(f); ok {
			offset, defaultCore = p.Offset, p.Core
		} else if spec.ArchPool == boards.PoolSTM32 {
			offset = "0x08000000"
			defaultCore = boards.STM32Core
		} else if spec.ArchPool.IsESP32() && len(s.esp32Cores) > 0 {
			coreOpts = s.esp32Cores
			defaultCore = s.defaultESP32Core
		}
		menus, presets := boards.OptionsSchemaForCore(spec.BaseFQBN, defaultCore)
		var optsByCore map[string][]boards.OptionMenuSpec
		if len(coreOpts) > 0 {
			optsByCore = make(map[string][]boards.OptionMenuSpec, len(coreOpts))
			for _, c := range coreOpts {
				cm, _ := boards.OptionsSchemaForCore(spec.BaseFQBN, c.Version)
				optsByCore[c.Version] = cm
			}
		}
		out = append(out, boardEntry{
			BaseFQBN:           spec.BaseFQBN,
			DisplayName:        boards.DisplayName(spec.BaseFQBN),
			ArchPool:           spec.ArchPool,
			Chip:               spec.Chip,
			FirmwareExt:        spec.Ext,
			FlashOffset:        offset,
			DefaultCoreVersion: defaultCore,
			CoreVersions:       coreOpts,
			Queue:              poolStats[spec.ArchPool],
			Options:            menus,
			OptionsByCore:      optsByCore,
			Presets:            presets,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"boards":           out,
		"max_queue_depth":  s.cfg.MaxQueueDepth,
		"max_source_files": boards.MaxSourceFiles,
		"max_source_bytes": boards.MaxTotalSourceSize,
		"project_sharing":  s.cfg.Shares != nil,
	})
}

func (s *Server) handleListLibraries(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	libs := s.libs.List()
	writeJSON(w, http.StatusOK, map[string]any{
		"libraries": libs,
		"count":     len(libs),
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	probeCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	checks := map[string]string{
		"repo":  "ok",
		"queue": "ok",
	}
	ready := true

	if hc, ok := s.cfg.Repo.(interface{ Ping(context.Context) error }); ok {
		if err := hc.Ping(probeCtx); err != nil {
			ready = false
			checks["repo"] = err.Error()
		}
	}
	if hc, ok := s.cfg.Broker.(interface{ Ping(context.Context) error }); ok {
		if err := hc.Ping(probeCtx); err != nil {
			ready = false
			checks["queue"] = err.Error()
		}
	}

	if !ready {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status": "not_ready",
			"checks": checks,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ready",
		"checks": checks,
	})
}

type submitJobRequest struct {
	FQBN           string            `json:"fqbn"`
	CoreVersion    string            `json:"core_version,omitempty"`
	BoardOptions   map[string]string `json:"board_options,omitempty"`
	Code           string            `json:"code,omitempty"`
	Files          map[string]string `json:"files,omitempty"`
	NoCache        bool              `json:"no_cache,omitempty"`
	StandardLink   bool              `json:"standard_link,omitempty"`
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
	MaxAttempts    int               `json:"max_attempts,omitempty"`
}

func (s *Server) resolveRequestedCoreVersion(spec boards.Spec, raw string) (string, error) {
	if boards.IsModelBoard(spec.BaseFQBN) && !s.cfg.EnableModels {
		return "", errors.New("board model compilation is not enabled")
	}
	v := strings.TrimSpace(raw)
	if p, ok := boards.ExtendedPlatform(spec.BaseFQBN); ok {
		if !s.cfg.EnableExtended {
			return "", errors.New("extended board compilation is not enabled")
		}
		if v != "" && v != p.Core {
			return "", fmt.Errorf("unsupported core_version %q for %s (supported: %s)", v, p.Name, p.Core)
		}
		return p.Core, nil
	}
	if spec.ArchPool == boards.PoolSTM32 {
		if !s.cfg.EnableSTM32 {
			return "", errors.New("STM32 compilation is not enabled")
		}
		if v != "" && v != boards.STM32Core {
			return "", fmt.Errorf("unsupported STM32 core_version %q (supported: %s)", v, boards.STM32Core)
		}
		return boards.STM32Core, nil
	}
	if spec.ArchPool == boards.PoolAVR {
		if boards.IsAVR32U4(spec.BaseFQBN) && !s.cfg.EnableAVR32U4 {
			return "", errors.New("ATmega32U4 compilation is not enabled")
		}
		if v == "" || v == "1.8.8" {
			return "", nil
		}
		return "", fmt.Errorf("unsupported AVR core_version %q (supported: 1.8.8)", v)
	}
	if v == "" {
		return s.defaultESP32Core, nil
	}
	if !s.esp32CoreAllow[v] {
		allowed := make([]string, 0, len(s.esp32Cores))
		for _, opt := range s.esp32Cores {
			allowed = append(allowed, opt.Version)
		}
		return "", fmt.Errorf("unsupported ESP32 core_version %q (supported: %s)", v, strings.Join(allowed, ", "))
	}
	return v, nil
}

type jobResponse struct {
	*jobs.Job
	Deduplicated  bool              `json:"deduplicated,omitempty"`
	QueuePosition int               `json:"queue_position,omitempty"`
	URLs          map[string]string `json:"urls"`
}

func formatJobResponse(j *jobs.Job, deduplicated bool, queuePos int) jobResponse {
	urls := map[string]string{
		"self":     "/v1/jobs/" + j.JobID,
		"events":   "/v1/jobs/" + j.JobID + "/events",
		"firmware": "/v1/jobs/" + j.JobID + "/firmware",
		"cancel":   "/v1/jobs/" + j.JobID + "/cancel",
	}
	if j.BuildHash != "" {
		urls["bom"] = "/v1/bom/" + j.BuildHash
	}
	if j.EnvironmentDigest != "" {
		urls["environment_bom"] = "/v1/bom/" + j.EnvironmentDigest
	}
	return jobResponse{Job: j, Deduplicated: deduplicated, QueuePosition: queuePos, URLs: urls}
}

func (s *Server) jobMetadata(ctx context.Context, id string) (*jobs.Job, error) {
	if reader, ok := s.cfg.Repo.(jobs.JobMetadataReader); ok {
		return reader.GetJobMetadata(ctx, id)
	}
	return s.cfg.Repo.GetJob(ctx, id)
}

func (s *Server) handleJobsCollection(w http.ResponseWriter, r *http.Request) {
	submitStart := time.Now()
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	principal, ok := s.resolvePrincipal(w, r, true)
	if !ok {
		s.cfg.Metrics.IncCounter("acbe_http_requests_total", map[string]string{"route": "submit_job", "class": "4xx"}, 1)
		return
	}

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, maxSubmitBodyBytes+1))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "failed to read request body")
		return
	}
	if len(rawBody) > maxSubmitBodyBytes {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "request body exceeds 2 MiB limit")
		return
	}

	var req submitJobRequest
	dec := json.NewDecoder(bytes.NewReader(rawBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json payload: "+err.Error())
		return
	}

	if req.IdempotencyKey == "" {
		req.IdempotencyKey = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	}
	if len(req.IdempotencyKey) > 128 {
		writeJSONError(w, http.StatusBadRequest, "idempotency_key exceeds 128 characters")
		return
	}
	if req.MaxAttempts < 0 || req.MaxAttempts > 10 {
		writeJSONError(w, http.StatusBadRequest, "max_attempts must be between 1 and 10")
		return
	}

	norm, err := boards.ValidateAndNormalize(req.FQBN, req.BoardOptions, req.Code, req.Files)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	if (norm.Spec.ArchPool == boards.PoolSTM32 || norm.Spec.ArchPool == boards.PoolExtended) && req.StandardLink {
		writeJSONError(w, http.StatusBadRequest, "standard_link is an ESP32 option")
		return
	}
	resolvedCore, err := s.resolveRequestedCoreVersion(norm.Spec, req.CoreVersion)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := boards.ValidateOptionsForCore(norm.Spec.BaseFQBN, resolvedCore, norm.BoardOptions); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	reqHash := computeSubmitRequestHash(norm, req.NoCache, req.StandardLink, resolvedCore)
	ownerStore, hasOwnerStore := s.cfg.Repo.(jobs.OwnerStore)

	// Step 1: Fast-path lookup of existing scoped idempotency entry BEFORE consuming rate-limit
	// tokens so genuine client retries succeed even under load. Fail closed (503) on DB errors.
	if req.IdempotencyKey != "" && hasOwnerStore {
		existing, lerr := ownerStore.LookupByIdempotencyKey(r.Context(), principal.OwnerID, req.IdempotencyKey)
		if lerr != nil && !errors.Is(lerr, jobs.ErrNotFound) {
			w.Header().Set("Retry-After", "3")
			s.cfg.Metrics.IncCounter("acbe_http_requests_total", map[string]string{"route": "submit_job", "class": "5xx"}, 1)
			writeJSONError(w, http.StatusServiceUnavailable, "idempotency check temporarily unavailable; retry shortly")
			return
		}
		if lerr == nil && existing != nil {
			if existing.RequestHash != "" && existing.RequestHash != reqHash {
				s.cfg.Metrics.IncCounter("acbe_http_requests_total", map[string]string{"route": "submit_job", "class": "4xx"}, 1)
				writeJSONError(w, http.StatusConflict, "idempotency_key was already used with a different request payload")
				return
			}
			qPos := 0
			if existing.Status == jobs.StatusQueued {
				if obs, ok := s.cfg.Repo.(jobs.QueueObserver); ok {
					qPos, _ = obs.QueuePosition(r.Context(), existing.JobID)
				}
			}
			s.notifyQueueChange()
			s.cfg.Metrics.IncCounter("acbe_http_requests_total", map[string]string{"route": "submit_job", "class": "2xx"}, 1)
			writeJSON(w, http.StatusAccepted, formatJobResponse(existing, true, qPos))
			return
		}
	}

	// Step 2: Rate limit checks apply to every new job submission (including fresh Idempotency-Keys).
	var admissionLimits jobs.CreateLimits
	if s.cfg.MaxQueueDepth > 0 {
		admissionLimits.MaxQueueDepth = s.cfg.MaxQueueDepth
	}
	if !principal.IsAdmin {
		if allowed, retrySec := s.ownerLimiter.Allow(principal.OwnerID); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			s.cfg.Metrics.IncCounter("acbe_http_requests_total", map[string]string{"route": "submit_job", "class": "4xx"}, 1)
			writeJSONError(w, http.StatusTooManyRequests, fmt.Sprintf("rate limit exceeded for session; retry after %ds", retrySec))
			return
		}
		if allowed, retrySec := s.ipLimiter.Allow(extractClientIP(r, s.cfg.TrustProxy)); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			s.cfg.Metrics.IncCounter("acbe_http_requests_total", map[string]string{"route": "submit_job", "class": "4xx"}, 1)
			writeJSONError(w, http.StatusTooManyRequests, fmt.Sprintf("rate limit exceeded for client network; retry after %ds", retrySec))
			return
		}
		if principal.IsAPIKey {
			admissionLimits.MaxActivePerOwner = s.cfg.MaxActivePerTenant
		} else {
			admissionLimits.MaxActivePerOwner = s.cfg.MaxActivePerOwner
		}
	}

	// A positive "no responders" is different from a broker outage: leave
	// transient transport failures to the transactional outbox as before.
	if probe, ok := s.cfg.Broker.(interface {
		RouteOffline(context.Context, queue.Route) bool
	}); ok && probe.RouteOffline(r.Context(), queue.Route{Pool: norm.Spec.ArchPool, Core: resolvedCore, Board: norm.Spec.BaseFQBN}) {
		w.Header().Set("Retry-After", "5")
		s.cfg.Metrics.IncCounter("acbe_http_requests_total", map[string]string{"route": "submit_job", "class": "5xx"}, 1)
		target := boards.DisplayName(norm.Spec.BaseFQBN)
		if resolvedCore != "" {
			target += " · Core " + resolvedCore
		}
		writeJSONError(w, http.StatusServiceUnavailable, target+" 暂无匹配的在线编译节点，请稍后重试。")
		return
	}

	jobIn := &jobs.Job{
		JobID:          jobs.NewJobID(),
		IdempotencyKey: req.IdempotencyKey,
		OwnerID:        principal.OwnerID,
		RequestHash:    reqHash,
		BaseFQBN:       norm.Spec.BaseFQBN,
		FullFQBN:       norm.FullFQBN,
		ArchPool:       norm.Spec.ArchPool,
		CoreVersion:    resolvedCore,
		BoardOptions:   norm.BoardOptions,
		SourceFiles:    norm.Files,
		NoCache:        req.NoCache,
		StandardLink:   req.StandardLink,
		MaxAttempts:    req.MaxAttempts,
	}

	waitCompile := r.URL.Query().Get("wait_compile") == "1"
	var waitDur time.Duration
	if rawWait := strings.TrimSpace(r.URL.Query().Get("wait_ms")); rawWait != "" {
		if ms, err := strconv.Atoi(rawWait); err == nil && ms > 0 {
			if ms > 1000 {
				ms = 1000
			}
			waitDur = time.Duration(ms) * time.Millisecond
		}
	}

	// Step 3: Atomically enforce per-owner active cap, global queue depth, and scoped idempotency
	// inside a single concurrency-protected repository admission operation (fail-closed on DB error).
	var (
		created *jobs.Job
		isNew   bool
	)
	if adm, ok := s.cfg.Repo.(jobs.AdmissionStore); ok {
		created, isNew, err = adm.CreateJobWithLimits(r.Context(), jobIn, admissionLimits)
	} else {
		// NewServer rejects repositories without atomic admission whenever any hard cap is active.
		created, isNew, err = s.cfg.Repo.CreateJob(r.Context(), jobIn)
	}
	if err != nil {
		switch {
		case errors.Is(err, jobs.ErrIdempotencyConflict):
			s.cfg.Metrics.IncCounter("acbe_http_requests_total", map[string]string{"route": "submit_job", "class": "4xx"}, 1)
			writeJSONError(w, http.StatusConflict, "idempotency_key was already used with a different request payload")
		case errors.Is(err, jobs.ErrOwnerActiveLimit):
			w.Header().Set("Retry-After", "5")
			s.cfg.Metrics.IncCounter("acbe_http_requests_total", map[string]string{"route": "submit_job", "class": "4xx"}, 1)
			writeJSONError(w, http.StatusTooManyRequests, fmt.Sprintf("too many active builds (max %d) for current session; wait for an in-flight build to finish", admissionLimits.MaxActivePerOwner))
		case errors.Is(err, jobs.ErrQueueFull):
			w.Header().Set("Retry-After", "5")
			s.cfg.Metrics.IncCounter("acbe_http_requests_total", map[string]string{"route": "submit_job", "class": "4xx"}, 1)
			writeJSONError(w, http.StatusTooManyRequests, fmt.Sprintf("build queue busy (max %d queued); retry shortly", admissionLimits.MaxQueueDepth))
		default:
			w.Header().Set("Retry-After", "3")
			s.cfg.Metrics.IncCounter("acbe_http_requests_total", map[string]string{"route": "submit_job", "class": "5xx"}, 1)
			writeJSONError(w, http.StatusServiceUnavailable, "create job temporarily unavailable: "+err.Error())
		}
		return
	}

	var (
		waitCh    <-chan struct{}
		waitUnsub func()
		published bool
	)
	if waitDur > 0 && (!req.NoCache || waitCompile) && isNew && created.Status == jobs.StatusQueued {
		if watcher, ok := s.cfg.Repo.(jobs.EventWatcher); ok {
			waitCh, waitUnsub = watcher.WatchJobEvents(r.Context(), created.JobID)
			defer waitUnsub()
		}
	}

	if isNew {
		s.recordJobSubmitAnalytics(r, principal, created.JobID, created.BaseFQBN, created.CoreVersion)
		ob, hasOutbox := s.cfg.Repo.(jobs.OutboxStore)
		pubCtx := r.Context()
		var pubCancel context.CancelFunc
		if hasOutbox {
			pubCtx, pubCancel = context.WithTimeout(r.Context(), 2*time.Second)
		}
		pubErr := s.cfg.Broker.PublishJob(pubCtx, queue.JobMessage{
			JobID:       created.JobID,
			ArchPool:    created.ArchPool,
			CoreVersion: created.CoreVersion,
			BaseFQBN:    created.BaseFQBN,
			Attempt:     0,
			EnqueuedAt:  created.CreatedAt,
		})
		if pubCancel != nil {
			pubCancel()
		}
		if pubErr != nil {
			if !hasOutbox {
				_, _ = s.cfg.Repo.CancelJob(r.Context(), created.JobID, "queue dispatch failed: "+pubErr.Error())
				s.cfg.Metrics.IncCounter("acbe_http_requests_total", map[string]string{"route": "submit_job", "class": "5xx"}, 1)
				writeJSONError(w, http.StatusServiceUnavailable, "enqueue job failed: "+pubErr.Error())
				return
			}
			// Durable outbox entry was committed atomically in CreateJob; background Outbox Relay
			// will deliver the job to JetStream automatically once the broker recovers.
			s.cfg.Metrics.IncCounter("acbe_outbox_dispatches_total", map[string]string{
				"arch_pool": string(created.ArchPool),
				"outcome":   "deferred",
			}, 1)
		} else {
			published = true
			if hasOutbox {
				_ = ob.MarkOutboxDispatchedByJob(r.Context(), created.JobID, 0)
			}
		}
		s.notifyQueueChange()
		s.cfg.Metrics.IncCounter("acbe_jobs_total", map[string]string{
			"arch_pool": string(created.ArchPool),
			"board":     created.BaseFQBN,
			"status":    string(jobs.StatusQueued),
		}, 1)
	}

	qPos := 0
	if created.Status == jobs.StatusQueued {
		if obs, ok := s.cfg.Repo.(jobs.QueueObserver); ok {
			qPos, _ = obs.QueuePosition(r.Context(), created.JobID)
		}
	}

	// wait_ms alone only waits for a cache hit. Opting in with wait_compile=1
	// also lets short builds finish on the POST, even when bypassing cache.
	// Neither option changes admission, cache lookup or the one second cap.
	if waitDur > 0 && waitCh != nil && published && qPos <= 1 && !created.Status.IsTerminal() {
		timer := time.NewTimer(waitDur)
		defer timer.Stop()
		listEvents := s.cfg.Repo.ListEvents
		if reader, ok := s.cfg.Repo.(jobs.EventHeaderReader); ok {
			listEvents = reader.ListEventHeaders
		}
		var lastSeq int64
		checkFastWait := func() (done bool, terminal *jobs.Job) {
			evs, lerr := listEvents(r.Context(), created.JobID, lastSeq)
			if lerr != nil {
				return true, nil
			}
			for _, ev := range evs {
				lastSeq = ev.Seq
				switch ev.EventType {
				case "succeeded", "failed", "cancelled":
					if latest, gerr := s.jobMetadata(r.Context(), created.JobID); gerr == nil && latest.Status.IsTerminal() {
						return true, latest
					}
				case "compiling", "log":
					if !waitCompile {
						return true, nil
					}
				case "requeued":
					return true, nil
				}
			}
			return false, nil
		}
		if done, terminal := checkFastWait(); done {
			if terminal != nil {
				created = terminal
				qPos = 0
			}
		} else {
		waitLoop:
			for {
				select {
				case <-r.Context().Done():
					break waitLoop
				case <-timer.C:
					if latest, gerr := s.jobMetadata(r.Context(), created.JobID); gerr == nil && latest.Status.IsTerminal() {
						created = latest
						qPos = 0
					}
					break waitLoop
				case _, ok := <-waitCh:
					if !ok {
						break waitLoop
					}
					if done, terminal := checkFastWait(); done {
						if terminal != nil {
							created = terminal
							qPos = 0
						}
						break waitLoop
					}
				}
			}
		}
	}

	s.notifyQueueChange()
	s.cfg.Metrics.IncCounter("acbe_http_requests_total", map[string]string{"route": "submit_job", "class": "2xx"}, 1)
	statusCode := http.StatusAccepted
	if waitDur > 0 && created.Status.IsTerminal() {
		statusCode = http.StatusOK
	}
	w.Header().Set("Server-Timing", fmt.Sprintf("submit;dur=%d", time.Since(submitStart).Milliseconds()))
	writeJSON(w, statusCode, formatJobResponse(created, !isNew, qPos))
}

func (s *Server) handleJobSubroutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/v1/jobs/")
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || parts[0] == "" {
		writeJSONError(w, http.StatusNotFound, "job id required")
		return
	}
	jobID := parts[0]

	if len(parts) == 1 {
		if r.Method != http.MethodGet {
			writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		s.handleGetJob(w, r, jobID)
		return
	}
	if len(parts) == 2 {
		switch parts[1] {
		case "events":
			if r.Method != http.MethodGet {
				writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
				return
			}
			s.handleJobEventsSSE(w, r, jobID)
			return
		case "firmware":
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
				return
			}
			s.handleDownloadFirmware(w, r, jobID)
			return
		case "cancel":
			if r.Method != http.MethodPost {
				writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
				return
			}
			s.handleCancelJob(w, r, jobID)
			return
		}
	}
	writeJSONError(w, http.StatusNotFound, "unknown job route")
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request, jobID string) {
	principal, ok := s.resolvePrincipal(w, r, false)
	if !ok {
		return
	}
	j, err := s.jobMetadata(r.Context(), jobID)
	if err != nil {
		if errors.Is(err, jobs.ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, "job not found")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.canAccessJob(principal, j) {
		writeJSONError(w, http.StatusNotFound, "job not found")
		return
	}
	qPos := 0
	if j.Status == jobs.StatusQueued {
		if obs, ok := s.cfg.Repo.(jobs.QueueObserver); ok {
			qPos, _ = obs.QueuePosition(r.Context(), j.JobID)
		}
	}
	s.cfg.Metrics.IncCounter("acbe_http_requests_total", map[string]string{"route": "get_job", "class": "2xx"}, 1)
	writeJSON(w, http.StatusOK, formatJobResponse(j, false, qPos))
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request, jobID string) {
	principal, ok := s.resolvePrincipal(w, r, false)
	if !ok {
		return
	}
	existing, err := s.jobMetadata(r.Context(), jobID)
	if err != nil {
		if errors.Is(err, jobs.ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, "job not found")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.canAccessJob(principal, existing) {
		writeJSONError(w, http.StatusNotFound, "job not found")
		return
	}
	j, err := s.cfg.Repo.CancelJob(r.Context(), jobID, "cancelled by client")
	if err != nil {
		if errors.Is(err, jobs.ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, "job not found")
			return
		}
		if errors.Is(err, jobs.ErrInvalidTransition) {
			writeJSONError(w, http.StatusConflict, err.Error())
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.notifyQueueChange()
	s.cfg.Metrics.IncCounter("acbe_jobs_total", map[string]string{
		"arch_pool": string(j.ArchPool),
		"board":     j.BaseFQBN,
		"status":    string(jobs.StatusCancelled),
	}, 1)
	writeJSON(w, http.StatusOK, formatJobResponse(j, false, 0))
}

func (s *Server) handleJobEventsSSE(w http.ResponseWriter, r *http.Request, jobID string) {
	principal, ok := s.resolvePrincipal(w, r, false)
	if !ok {
		return
	}
	j, err := s.jobMetadata(r.Context(), jobID)
	if err != nil {
		if errors.Is(err, jobs.ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, "job not found")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.canAccessJob(principal, j) {
		writeJSONError(w, http.StatusNotFound, "job not found")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	var lastSeq int64
	if raw := strings.TrimSpace(r.Header.Get("Last-Event-ID")); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
			lastSeq = parsed
		}
	} else if raw := strings.TrimSpace(r.URL.Query().Get("after_seq")); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
			lastSeq = parsed
		}
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	runningInterval := s.cfg.SSEPollInterval
	queuedInterval := s.cfg.SSEPollInterval * 3
	if queuedInterval > 750*time.Millisecond {
		queuedInterval = 750 * time.Millisecond
	}
	pollTimer := time.NewTimer(runningInterval)
	defer pollTimer.Stop()
	keepaliveTicker := time.NewTicker(s.cfg.SSEKeepalive)
	defer keepaliveTicker.Stop()

	includeQueueProgress := r.URL.Query().Get("queue_progress") == "1"
	var lastQueuePayload string
	var lastQueueEmit time.Time

	emitQueueProgress := func(j *jobs.Job) {
		if !includeQueueProgress || j == nil || j.Status != jobs.StatusQueued {
			return
		}
		if !lastQueueEmit.IsZero() && time.Since(lastQueueEmit) < time.Second {
			return
		}
		obs, ok := s.cfg.Repo.(jobs.QueueObserver)
		if !ok {
			return
		}
		pos, err := obs.QueuePosition(r.Context(), j.JobID)
		if err != nil || pos <= 0 {
			return
		}
		stats := s.cachedQueueStats(r.Context())
		ahead := pos - 1
		ps := stats[j.ArchPool]
		totQ, totR := queueTotals(stats)
		snap := sseQueueSnapshot{
			Position:       pos,
			Ahead:          ahead,
			Pool:           string(j.ArchPool),
			PoolQueued:     ps.Queued,
			PoolRunning:    ps.Running,
			AVRQueued:      stats[boards.PoolAVR].Queued,
			RISCVQueued:    stats[boards.PoolESP32RISCV].Queued,
			XtensaQueued:   stats[boards.PoolESP32Xtensa].Queued,
			ExtendedQueued: stats[boards.PoolExtended].Queued,
			STM32Queued:    stats[boards.PoolSTM32].Queued,
			TotalQueued:    totQ,
			TotalRunning:   totR,
			ETASec:         estimateQueueWaitSec(j.ArchPool, ahead, stats),
		}
		b, merr := json.Marshal(snap)
		if merr != nil {
			return
		}
		lastQueueEmit = time.Now()
		sPayload := string(b)
		if sPayload == lastQueuePayload {
			return
		}
		lastQueuePayload = sPayload
		_, _ = fmt.Fprintf(w, "event: queue\ndata: %s\n\n", sPayload)
		flusher.Flush()
	}

	flushEvents := func() (done bool, status jobs.Status, err error) {
		evs, err := s.cfg.Repo.ListEvents(r.Context(), jobID, lastSeq)
		if err != nil {
			return true, "", err
		}
		for _, ev := range evs {
			payload := string(ev.Payload)
			if payload == "" {
				payload = "{}"
			}
			if _, werr := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.Seq, ev.EventType, payload); werr != nil {
				return true, "", werr
			}
			lastSeq = ev.Seq
		}
		if len(evs) > 0 {
			flusher.Flush()
		}
		j, err := s.jobMetadata(r.Context(), jobID)
		if err != nil {
			return true, "", err
		}
		if j.Status == jobs.StatusQueued {
			emitQueueProgress(j)
		}
		if j.Status.IsTerminal() {
			// Drain any final event appended concurrently right before terminal transition
			finalEvs, _ := s.cfg.Repo.ListEvents(r.Context(), jobID, lastSeq)
			for _, ev := range finalEvs {
				payload := string(ev.Payload)
				if payload == "" {
					payload = "{}"
				}
				_, _ = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.Seq, ev.EventType, payload)
				lastSeq = ev.Seq
			}
			flusher.Flush()
			return true, j.Status, nil
		}
		return false, j.Status, nil
	}

	nextInterval := func(st jobs.Status) time.Duration {
		if st == jobs.StatusQueued {
			return queuedInterval
		}
		return runningInterval
	}

	var notifyCh <-chan struct{}
	if watcher, ok := s.cfg.Repo.(jobs.EventWatcher); ok {
		var unsub func()
		notifyCh, unsub = watcher.WatchJobEvents(r.Context(), jobID)
		defer unsub()
	}

	done, curStatus, _ := flushEvents()
	if done {
		return
	}
	resetPoll := func(st jobs.Status) {
		if !pollTimer.Stop() {
			select {
			case <-pollTimer.C:
			default:
			}
		}
		pollTimer.Reset(nextInterval(st))
	}
	resetPoll(curStatus)

	for {
		select {
		case <-r.Context().Done():
			return
		case <-notifyCh:
			done, st, _ := flushEvents()
			if done {
				return
			}
			resetPoll(st)
		case <-pollTimer.C:
			done, st, _ := flushEvents()
			if done {
				return
			}
			pollTimer.Reset(nextInterval(st))
		case <-keepaliveTicker.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) handleDownloadFirmware(w http.ResponseWriter, r *http.Request, jobID string) {
	principal, ok := s.resolvePrincipal(w, r, false)
	if !ok {
		return
	}
	j, err := s.jobMetadata(r.Context(), jobID)
	if err != nil {
		if errors.Is(err, jobs.ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, "job not found")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.canAccessJob(principal, j) {
		writeJSONError(w, http.StatusNotFound, "job not found")
		return
	}
	if j.Status != jobs.StatusSucceeded {
		writeJSONError(w, http.StatusConflict, fmt.Sprintf("firmware unavailable while job status is %s", j.Status))
		return
	}
	if j.ArtifactKey == "" || j.FirmwareSHA256 == "" || j.FirmwareSize <= 0 {
		writeJSONError(w, http.StatusInternalServerError, "job succeeded without valid artifact metadata")
		return
	}
	// Stale IDE tabs write the whole merged image. Keep explicit file
	// navigation and non-browser API downloads backwards compatible.
	if j.ArchPool.IsESP32() && r.Header.Get("Sec-Fetch-Site") == "same-origin" &&
		r.Header.Get("Sec-Fetch-Dest") == "empty" && r.Header.Get("X-ACBE-ESP-Flash") != "segments-v1" {
		writeJSONError(w, http.StatusPreconditionRequired, "Refresh the IDE before flashing ESP32 firmware")
		return
	}

	gzipEligible := j.FirmwareSize >= smallFirmwareBuffer
	useGzip := gzipEligible && r.Method == http.MethodGet && acceptsFirmwareGzip(r.Header)
	var cachedGzip []byte

	// Verify the full object before sending success headers, including HEAD and cached gzip.
	var (
		dst   io.Writer = io.Discard
		buf   *firmwareBuffer
		spool *os.File
	)
	if r.Method == http.MethodGet {
		compressedOnly := useGzip && j.FirmwareSize > largeFirmwareBuffer
		bufferSize := j.FirmwareSize
		if compressedOnly {
			// Only the compressed representation can fit in a buffer.
			bufferSize = maxCachedGzipBytes
		}
		buf = s.takeFirmwareBuffer(bufferSize)
		if buf != nil {
			defer buf.release()
			if useGzip && s.firmwareGzipCache.copyTo(j.FirmwareSHA256, buf) {
				cachedGzip = buf.data
			} else if !compressedOnly {
				dst = buf
			}
		}
		if dst == io.Discard && cachedGzip == nil {
			spool, err = os.CreateTemp(s.cfg.SpoolDir, "acbe-dl-*.tmp")
			if err != nil {
				writeJSONError(w, http.StatusInternalServerError, "failed to allocate download spool")
				return
			}
			defer func() {
				_ = spool.Close()
				_ = os.Remove(spool.Name())
			}()
			dst = spool
		}
	}

	res := storage.FetchVerifiedCacheArtifact(r.Context(), s.cfg.Storage, j.ArtifactKey, dst, j.FirmwareSHA256, j.FirmwareSize)
	if !res.Hit {
		if res.Invalidated {
			s.cfg.Metrics.IncCounter("acbe_cache_lookups_total", map[string]string{
				"arch_pool": string(j.ArchPool),
				"result":    "invalidated_" + res.Reason,
			}, 1)
			if j.BuildHash != "" {
				_ = jobs.InvalidateCacheIfKey(r.Context(), s.cfg.Repo, j.BuildHash, j.ArtifactKey)
			}
			writeJSONError(w, http.StatusBadGateway, fmt.Sprintf("artifact integrity verification failed (%s): %v", res.Reason, res.Cause))
			return
		}
		if res.Reason == "not_found" {
			writeJSONError(w, http.StatusNotFound, "firmware artifact missing in object store")
			return
		}
		writeJSONError(w, http.StatusBadGateway, fmt.Sprintf("artifact fetch error: %v", res.Cause))
		return
	}

	var body io.Reader
	if spool != nil {
		if _, err := spool.Seek(0, io.SeekStart); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "failed to rewind verified artifact")
			return
		}
		body = spool
	} else if buf != nil && cachedGzip == nil {
		body = bytes.NewReader(buf.data)
	}

	fwName := j.FirmwareName
	if fwName == "" {
		fwName = "firmware.bin"
	}
	s.cfg.Metrics.ObserveHistogram("acbe_artifact_download_bytes", map[string]string{
		"arch_pool": string(j.ArchPool),
		"board":     j.BaseFQBN,
	}, float64(j.FirmwareSize))
	s.cfg.Metrics.IncCounter("acbe_http_requests_total", map[string]string{"route": "download_firmware", "class": "2xx"}, 1)
	s.recordFirmwareDownloadAnalytics(r, principal, j.JobID, j.BaseFQBN, j.CoreVersion)

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fwName))
	w.Header().Set("X-Firmware-SHA256", j.FirmwareSHA256)
	w.Header().Set("X-Build-Hash", j.BuildHash)
	w.Header().Set("X-Environment-Digest", j.EnvironmentDigest)
	if j.CoreVersion != "" {
		w.Header().Set("X-Core-Version", j.CoreVersion)
	}
	w.Header().Set("X-Cache-Hit", strconv.FormatBool(j.CacheHit))
	w.Header().Set("X-Uncompressed-Length", strconv.FormatInt(j.FirmwareSize, 10))
	if p, ok := boards.ExtendedPlatform(j.BaseFQBN); ok && j.ArchPool == boards.PoolExtended {
		spec, _ := boards.Lookup(j.BaseFQBN)
		if fwName == "firmware"+spec.Ext {
			w.Header().Set("X-Flash-Offset", p.Offset)
			w.Header().Set("X-Firmware-Ext", spec.Ext)
		}
	} else if strings.HasSuffix(fwName, ".merged.bin") {
		w.Header().Set("X-Flash-Offset", "0x0")
		w.Header().Set("X-Firmware-Ext", ".merged.bin")
	} else if strings.HasSuffix(fwName, ".hex") {
		w.Header().Set("X-Firmware-Ext", ".hex")
	} else if j.ArchPool == boards.PoolSTM32 && strings.HasSuffix(fwName, ".bin") {
		w.Header().Set("X-Firmware-Ext", ".bin")
		w.Header().Set("X-Flash-Offset", "0x08000000")
	}

	if gzipEligible {
		w.Header().Add("Vary", "Accept-Encoding")
	}
	if useGzip {
		captureLimit := 0
		if buf != nil && cachedGzip == nil && s.firmwareGzipCache.shouldCapture(j.FirmwareSHA256) {
			captureLimit = min(maxCachedGzipBytes, buf.size)
		}
		s.writeFirmwareGzip(w, body, j.FirmwareSHA256, cachedGzip, captureLimit)
		return
	}

	w.Header().Set("Content-Length", strconv.FormatInt(j.FirmwareSize, 10))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = io.Copy(w, body)
	}
}

// handleGetBoM serves the official Control Plane GET /v1/bom/{digest} endpoint,
// checking the optional local bom.Store and falling back to A5 Object Storage,
// ALWAYS cryptographically re-verifying the manifest via bom.VerifyRawManifest.
func (s *Server) handleGetBoM(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if _, ok := s.resolvePrincipal(w, r, false); !ok {
		return
	}
	digest := strings.TrimPrefix(r.URL.Path, "/v1/bom/")
	normDigest, err := storage.NormalizeSHA256(digest)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid digest format (expected 64 lowercase hex chars)")
		return
	}

	var raw []byte
	if s.cfg.BoMStore != nil {
		b, getErr := s.cfg.BoMStore.Get(normDigest)
		if getErr == nil {
			raw = b
		} else if !errors.Is(getErr, os.ErrNotExist) {
			writeJSONError(w, http.StatusInternalServerError, "bom integrity error: "+getErr.Error())
			return
		}
	}

	if raw == nil && s.cfg.Storage != nil {
		objKey, keyErr := storage.BoMObjectKey(normDigest)
		if keyErr == nil {
			var buf bytes.Buffer
			_, dlErr := storage.DownloadAndVerify(r.Context(), s.cfg.Storage, objKey, &buf, storage.GetOptions{})
			if dlErr == nil {
				if verErr := bom.VerifyRawManifest(normDigest, buf.Bytes()); verErr != nil {
					writeJSONError(w, http.StatusInternalServerError, "bom integrity error: "+verErr.Error())
					return
				}
				raw = buf.Bytes()
			} else if !errors.Is(dlErr, storage.ErrNotFound) {
				writeJSONError(w, http.StatusInternalServerError, "bom storage verification error: "+dlErr.Error())
				return
			}
		}
	}

	if raw == nil {
		writeJSONError(w, http.StatusNotFound, "bom manifest not found")
		return
	}

	sum := sha256.Sum256(raw)
	s.cfg.Metrics.IncCounter("acbe_http_requests_total", map[string]string{"route": "get_bom", "class": "2xx"}, 1)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-BoM-Schema-Version", strconv.Itoa(bom.SchemaVersion))
	w.Header().Set("X-BoM-Manifest-SHA256", hex.EncodeToString(sum[:]))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, _ := json.Marshal(v)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
