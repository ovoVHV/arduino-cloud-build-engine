package jobs

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

//go:embed migrations/001_phase3a_jobs.sql
var initialMigrationSQL string

//go:embed migrations/002_studio_survey.sql
var surveyMigrationSQL string

//go:embed migrations/003_ops_sessions.sql
var opsMigrationSQL string

//go:embed migrations/004_product_ops_analytics.sql
var analyticsMigrationSQL string

//go:embed migrations/005_build_stages.sql
var stagesMigrationSQL string

// PostgresRepository implements durable distributed job state management on PostgreSQL using pgx/v5.
type PostgresRepository struct {
	pool *pgxpool.Pool

	watchMu      sync.Mutex
	watchStarted bool
	watchCancel  context.CancelFunc
	watchSubs    map[string]map[chan struct{}]struct{}
}

// NewPostgresRepository connects to PostgreSQL and optionally runs idempotent schema migrations.
func NewPostgresRepository(ctx context.Context, dsn string, autoMigrate bool) (*PostgresRepository, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("jobs: postgres DSN is required")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("jobs: parse postgres DSN: %w", err)
	}
	if cfg.MaxConns < 32 {
		cfg.MaxConns = 32
	}
	if cfg.MinConns < 2 {
		cfg.MinConns = 2
	}
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.MaxConnIdleTime = 5 * time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("jobs: connect postgres: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("jobs: ping postgres: %w", err)
	}
	repo := &PostgresRepository{pool: pool}
	if autoMigrate {
		if err := repo.Migrate(ctx); err != nil {
			pool.Close()
			return nil, err
		}
	}
	return repo, nil
}

// Close releases the PostgreSQL connection pool and stops any background LISTEN loop.
func (p *PostgresRepository) Close() {
	p.watchMu.Lock()
	cancel := p.watchCancel
	p.watchCancel = nil
	p.watchMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if p.pool != nil {
		p.pool.Close()
	}
}

const pgNotifyChannel = "acbe_job_events"

// WatchJobEvents subscribes to near-instant PostgreSQL LISTEN/NOTIFY wakeups whenever any row
// is committed into build_job_events for jobID. A single shared LISTEN connection serves all
// concurrent SSE clients and reconnects automatically if the database restarts.
func (p *PostgresRepository) WatchJobEvents(ctx context.Context, jobID string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	if p.pool == nil || jobID == "" {
		return ch, func() {}
	}

	p.watchMu.Lock()
	if p.watchSubs == nil {
		p.watchSubs = make(map[string]map[chan struct{}]struct{})
	}
	if p.watchSubs[jobID] == nil {
		p.watchSubs[jobID] = make(map[chan struct{}]struct{})
	}
	p.watchSubs[jobID][ch] = struct{}{}
	if !p.watchStarted {
		p.watchStarted = true
		loopCtx, cancel := context.WithCancel(context.Background())
		p.watchCancel = cancel
		go p.runNotifyListener(loopCtx)
	}
	p.watchMu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			p.watchMu.Lock()
			if set, ok := p.watchSubs[jobID]; ok {
				delete(set, ch)
				if len(set) == 0 {
					delete(p.watchSubs, jobID)
				}
			}
			p.watchMu.Unlock()
		})
	}
	return ch, unsub
}

func (p *PostgresRepository) notifySubscribers(jobID string) {
	p.watchMu.Lock()
	defer p.watchMu.Unlock()
	if jobID == "" {
		// Broadcast on reconnect so any waiting SSE stream flushes missed events immediately.
		for _, set := range p.watchSubs {
			for ch := range set {
				select {
				case ch <- struct{}{}:
				default:
				}
			}
		}
		return
	}
	for ch := range p.watchSubs[jobID] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (p *PostgresRepository) runNotifyListener(ctx context.Context) {
	backoff := 200 * time.Millisecond
	for {
		if ctx.Err() != nil {
			return
		}
		conn, err := p.pool.Acquire(ctx)
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 3*time.Second {
				backoff *= 2
			}
			continue
		}
		if _, err := conn.Exec(ctx, "LISTEN "+pgNotifyChannel); err != nil {
			conn.Release()
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			continue
		}
		backoff = 200 * time.Millisecond
		// Wake active watchers once on (re)connect in case events landed during reconnect.
		p.notifySubscribers("")
		for {
			n, err := conn.Conn().WaitForNotification(ctx)
			if err != nil {
				conn.Release()
				break
			}
			if n != nil && n.Payload != "" {
				p.notifySubscribers(n.Payload)
			}
		}
	}
}

// Pool returns the underlying PostgreSQL connection pool for co-located internal subsystems
// such as durable product analytics without opening duplicate connection pools.
func (p *PostgresRepository) Pool() *pgxpool.Pool {
	if p == nil {
		return nil
	}
	return p.pool
}

// Ping verifies live connectivity to PostgreSQL for /readyz probes.
func (p *PostgresRepository) Ping(ctx context.Context) error {
	if p.pool == nil {
		return errors.New("jobs: postgres pool is nil")
	}
	return p.pool.Ping(ctx)
}

// Migrate executes the embedded idempotent Phase-3A DDL migration.
func (p *PostgresRepository) Migrate(ctx context.Context) error {
	if _, err := p.pool.Exec(ctx, initialMigrationSQL); err != nil {
		return fmt.Errorf("jobs: apply postgres migration: %w", err)
	}
	if _, err := p.pool.Exec(ctx, surveyMigrationSQL); err != nil {
		return fmt.Errorf("jobs: apply survey migration: %w", err)
	}
	if _, err := p.pool.Exec(ctx, opsMigrationSQL); err != nil {
		return fmt.Errorf("jobs: apply ops migration: %w", err)
	}
	if _, err := p.pool.Exec(ctx, analyticsMigrationSQL); err != nil {
		return fmt.Errorf("jobs: apply analytics migration: %w", err)
	}
	if _, err := p.pool.Exec(ctx, stagesMigrationSQL); err != nil {
		return fmt.Errorf("jobs: apply build stages migration: %w", err)
	}
	return nil
}

func scanJob(row pgx.Row) (*Job, error) {
	var j Job
	var idemp *string
	var archPool string
	var status string
	var optsJSON, filesJSON []byte
	err := row.Scan(
		&j.JobID, &idemp, &j.BaseFQBN, &j.FullFQBN, &archPool,
		&optsJSON, &filesJSON, &j.NoCache,
		&status, &j.Attempt, &j.MaxAttempts,
		&j.WorkerID, &j.LeaseToken, &j.LeaseExpiresAt,
		&j.BuildHash, &j.EnvironmentDigest, &j.CacheHit,
		&j.ArtifactKey, &j.FirmwareName, &j.FirmwareSize, &j.FirmwareSHA256, &j.PartitionSHA256,
		&j.FlashBytes, &j.FlashMaxBytes, &j.RAMBytes, &j.RAMMaxBytes,
		&j.CompileMS, &j.LogTail, &j.LogTruncated, &j.ErrorMessage,
		&j.CreatedAt, &j.StartedAt, &j.FinishedAt, &j.UpdatedAt,
		&j.OwnerID, &j.RequestHash, &j.StandardLink, &j.LinkMode, &j.CoreVersion,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if idemp != nil {
		j.IdempotencyKey = *idemp
	}
	j.ArchPool = boards.ArchPool(archPool)
	j.Status = Status(status)
	if len(optsJSON) > 0 {
		_ = json.Unmarshal(optsJSON, &j.BoardOptions)
	}
	if len(filesJSON) > 0 {
		_ = json.Unmarshal(filesJSON, &j.SourceFiles)
	}
	return &j, nil
}

// Keep scanJob's column order identical without fetching or decoding the
// (potentially TOASTed) source JSON for HTTP status and event reads.
const jobSelectPrefix = `
	job_id, idempotency_key, base_fqbn, full_fqbn, arch_pool,
	board_options, `
const jobSelectSuffix = `, no_cache,
	status, attempt, max_attempts,
	worker_id, lease_token, lease_expires_at,
	build_hash, environment_digest, cache_hit,
	artifact_key, firmware_name, firmware_size, firmware_sha256, partition_sha256,
	flash_bytes, flash_max_bytes, ram_bytes, ram_max_bytes,
	compile_ms, log_tail, log_truncated, error_message,
	created_at, started_at, finished_at, updated_at,
	owner_id, request_hash, standard_link, link_mode, core_version`

const jobSelectCols = jobSelectPrefix + "source_files" + jobSelectSuffix
const jobMetadataCols = jobSelectPrefix + "NULL::jsonb" + jobSelectSuffix

const (
	pgLockQueueAdmission int32 = 728391001
	pgLockOwnerAdmission int32 = 728391002
)

func (p *PostgresRepository) CreateJob(ctx context.Context, in *Job) (*Job, bool, error) {
	return p.CreateJobWithLimits(ctx, in, CreateLimits{})
}

func (p *PostgresRepository) CreateJobWithLimits(ctx context.Context, in *Job, limits CreateLimits) (*Job, bool, error) {
	if in == nil || strings.TrimSpace(in.JobID) == "" {
		return nil, false, errors.New("jobs: JobID is required")
	}
	maxAtt := in.MaxAttempts
	if maxAtt <= 0 {
		maxAtt = DefaultMaxAttempts
	}
	optsJSON, err := json.Marshal(in.BoardOptions)
	if err != nil {
		return nil, false, err
	}
	if len(in.BoardOptions) == 0 {
		optsJSON = []byte(`{}`)
	}
	filesJSON, err := json.Marshal(in.SourceFiles)
	if err != nil {
		return nil, false, err
	}

	var idempPtr *string
	if in.IdempotencyKey != "" {
		k := in.IdempotencyKey
		idempPtr = &k
	}

	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Acquire deterministic transaction-scoped advisory locks in canonical order
	// (global queue lock -> per-owner lock) so concurrent admission checks and inserts
	// are strictly serialized with zero deadlock risk.
	if limits.MaxQueueDepth > 0 {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, 0)`, pgLockQueueAdmission); err != nil {
			return nil, false, err
		}
	}
	if limits.MaxActivePerOwner > 0 {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, hashtext($2))`, pgLockOwnerAdmission, in.OwnerID); err != nil {
			return nil, false, err
		}
	}

	// Re-check scoped idempotency inside the locked transaction so genuine retries never fail quotas.
	if idempPtr != nil {
		existing, selErr := scanJob(tx.QueryRow(ctx,
			`SELECT `+jobSelectCols+` FROM build_jobs WHERE owner_id = $1 AND idempotency_key = $2`,
			in.OwnerID, *idempPtr))
		if selErr == nil && existing != nil {
			if existing.RequestHash != "" && in.RequestHash != "" && existing.RequestHash != in.RequestHash {
				return nil, false, ErrIdempotencyConflict
			}
			return existing, false, nil
		}
		if selErr != nil && !errors.Is(selErr, ErrNotFound) {
			return nil, false, selErr
		}
	}

	if limits.MaxActivePerOwner > 0 {
		var active int
		if err := tx.QueryRow(ctx,
			`SELECT COUNT(*) FROM build_jobs WHERE owner_id = $1 AND status IN ('queued', 'running')`,
			in.OwnerID).Scan(&active); err != nil {
			return nil, false, err
		}
		if active >= limits.MaxActivePerOwner {
			return nil, false, ErrOwnerActiveLimit
		}
	}
	if limits.MaxQueueDepth > 0 {
		var queued int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM build_jobs WHERE status = 'queued'`).Scan(&queued); err != nil {
			return nil, false, err
		}
		if queued >= limits.MaxQueueDepth {
			return nil, false, ErrQueueFull
		}
	}

	created, err := scanJob(tx.QueryRow(ctx, `
		INSERT INTO build_jobs (
			job_id, idempotency_key, owner_id, request_hash, base_fqbn, full_fqbn, arch_pool, core_version,
			board_options, source_files, no_cache, standard_link, status, attempt, max_attempts
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, 'queued', 0, $13)
		ON CONFLICT (owner_id, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING
		RETURNING `+jobMetadataCols,
		in.JobID, idempPtr, in.OwnerID, in.RequestHash, in.BaseFQBN, in.FullFQBN, string(in.ArchPool), in.CoreVersion,
		optsJSON, filesJSON, in.NoCache, in.StandardLink, maxAtt,
	))
	if err != nil {
		if errors.Is(err, ErrNotFound) && idempPtr != nil {
			// Concurrent request with the same (owner_id, idempotency_key) committed first; roll back our
			// empty tx and return the winning job (or 409 conflict if request_hash differs).
			_ = tx.Rollback(ctx)
			existing, selErr := scanJob(p.pool.QueryRow(ctx,
				`SELECT `+jobSelectCols+` FROM build_jobs WHERE owner_id = $1 AND idempotency_key = $2`,
				in.OwnerID, *idempPtr))
			if selErr != nil {
				return nil, false, selErr
			}
			if existing.RequestHash != "" && in.RequestHash != "" && existing.RequestHash != in.RequestHash {
				return nil, false, ErrIdempotencyConflict
			}
			return existing, false, nil
		}
		return nil, false, err
	}

	evPayload, _ := marshalEventPayload(map[string]any{
		"status":    created.Status,
		"arch_pool": created.ArchPool,
		"fqbn":      created.FullFQBN,
	})
	if _, err := tx.Exec(ctx, `INSERT INTO build_job_events (job_id, event_type, payload) VALUES ($1, 'queued', $2)`,
		created.JobID, []byte(evPayload)); err != nil {
		return nil, false, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO job_dispatch_outbox (job_id, arch_pool, attempt, enqueued_at, next_retry_at)
		VALUES ($1, $2, 0, $3, $3)`,
		created.JobID, string(created.ArchPool), created.CreatedAt); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, false, err
	}
	// Only a fresh insert has the caller's source. Avoid returning and decoding
	// the same JSON under the admission locks; retries use the stored job above.
	created.SourceFiles = maps.Clone(in.SourceFiles)
	return created, true, nil
}

func (p *PostgresRepository) LookupByIdempotencyKey(ctx context.Context, ownerID, idempotencyKey string) (*Job, error) {
	if idempotencyKey == "" {
		return nil, ErrNotFound
	}
	return scanJob(p.pool.QueryRow(ctx,
		`SELECT `+jobSelectCols+` FROM build_jobs WHERE owner_id = $1 AND idempotency_key = $2`,
		ownerID, idempotencyKey))
}

func (p *PostgresRepository) CountActiveByOwner(ctx context.Context, ownerID string) (int, error) {
	var n int
	if err := p.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM build_jobs WHERE owner_id = $1 AND status IN ('queued', 'running')`,
		ownerID).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

func (p *PostgresRepository) GetJob(ctx context.Context, jobID string) (*Job, error) {
	return scanJob(p.pool.QueryRow(ctx, `SELECT `+jobSelectCols+` FROM build_jobs WHERE job_id = $1`, jobID))
}

func (p *PostgresRepository) GetJobMetadata(ctx context.Context, jobID string) (*Job, error) {
	return scanJob(p.pool.QueryRow(ctx, `SELECT `+jobMetadataCols+` FROM build_jobs WHERE job_id = $1`, jobID))
}

func (p *PostgresRepository) ClaimJob(ctx context.Context, jobID, workerID string, leaseDuration time.Duration) (*LeaseClaim, error) {
	if strings.TrimSpace(workerID) == "" || leaseDuration.Microseconds() <= 0 {
		return nil, errors.New("jobs: workerID and positive leaseDuration required")
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tok := NewLeaseToken()

	j, err := scanJob(tx.QueryRow(ctx, `
		WITH locked AS (SELECT job_id FROM build_jobs WHERE job_id=$1 AND status='queued' FOR UPDATE)
		UPDATE build_jobs
		SET status = 'running',
		    attempt = attempt + 1,
		    worker_id = $2,
		    lease_token = $3,
		    lease_expires_at = clock_timestamp() + $4::bigint * interval '1 microsecond',
		    started_at = COALESCE(started_at, clock_timestamp()),
		    updated_at = clock_timestamp(),
		    reconcile_count = 0,
		    next_reconcile_at = NULL
		WHERE job_id = (SELECT job_id FROM locked) AND status = 'queued'
		RETURNING `+jobSelectCols,
		jobID, workerID, tok, leaseDuration.Microseconds(),
	))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			var status string
			if err2 := tx.QueryRow(ctx, `SELECT status FROM build_jobs WHERE job_id = $1`, jobID).Scan(&status); err2 != nil {
				if errors.Is(err2, pgx.ErrNoRows) {
					return nil, ErrNotFound
				}
				return nil, err2
			}
			return nil, fmt.Errorf("%w: cannot claim job %s in status %s", ErrInvalidTransition, jobID, status)
		}
		return nil, err
	}

	exp := *j.LeaseExpiresAt
	evPayload, _ := marshalEventPayload(map[string]any{
		"status":           j.Status,
		"worker_id":        workerID,
		"attempt":          j.Attempt,
		"lease_expires_at": exp,
	})
	if _, err := tx.Exec(ctx, `DELETE FROM job_dispatch_outbox WHERE job_id = $1`, jobID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO build_job_events (job_id, event_type, payload) VALUES ($1, 'started', $2)`,
		jobID, []byte(evPayload)); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &LeaseClaim{Job: j, LeaseToken: tok, LeaseExpiresAt: exp}, nil
}

func (p *PostgresRepository) RenewLease(ctx context.Context, jobID, workerID, leaseToken string, leaseDuration time.Duration) (time.Time, error) {
	if leaseDuration.Microseconds() <= 0 {
		return time.Time{}, ErrLeaseMismatch
	}
	var exp time.Time
	err := p.pool.QueryRow(ctx, `
		WITH locked AS (SELECT job_id FROM build_jobs WHERE job_id=$1 FOR UPDATE)
		UPDATE build_jobs
		SET lease_expires_at = clock_timestamp() + $4::bigint * interval '1 microsecond', updated_at = clock_timestamp()
		WHERE job_id = (SELECT job_id FROM locked) AND status = 'running' AND worker_id = $2 AND lease_token = $3
		  AND lease_expires_at > clock_timestamp() RETURNING lease_expires_at`,
		jobID, workerID, leaseToken, leaseDuration.Microseconds(),
	).Scan(&exp)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, ErrLeaseMismatch
	}
	return exp, err
}

func (p *PostgresRepository) AppendEvent(ctx context.Context, claim *LeaseClaim, eventType string, payload map[string]any) (*JobEvent, error) {
	if claim == nil || claim.Job == nil {
		return nil, ErrLeaseMismatch
	}
	raw, err := marshalEventPayload(claim.eventPayload(payload))
	if err != nil {
		return nil, err
	}
	var ev JobEvent
	var payloadBytes []byte
	err = p.pool.QueryRow(ctx, `
		WITH locked AS (SELECT job_id,status,worker_id,lease_token,attempt,lease_expires_at FROM build_jobs WHERE job_id=$1 FOR UPDATE)
		INSERT INTO build_job_events (job_id, event_type, payload)
		SELECT job_id,$2,$3 FROM locked
		WHERE status='running' AND worker_id=$4 AND lease_token=$5 AND attempt=$6
		  AND lease_expires_at > clock_timestamp()
		RETURNING seq, job_id, event_type, payload, created_at`,
		claim.Job.JobID, eventType, []byte(raw), claim.Job.WorkerID, claim.LeaseToken, claim.Job.Attempt,
	).Scan(&ev.Seq, &ev.JobID, &ev.EventType, &payloadBytes, &ev.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrLeaseMismatch
	}
	if err != nil {
		return nil, err
	}
	ev.Payload = json.RawMessage(payloadBytes)
	return &ev, nil
}

func (p *PostgresRepository) ListEventHeaders(ctx context.Context, jobID string, afterSeq int64) ([]JobEvent, error) {
	rows, err := p.pool.Query(ctx, `SELECT seq, event_type FROM build_job_events
		WHERE job_id = $1 AND seq > $2 ORDER BY seq`, jobID, afterSeq)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (JobEvent, error) {
		ev := JobEvent{JobID: jobID}
		err := row.Scan(&ev.Seq, &ev.EventType)
		return ev, err
	})
}

func (p *PostgresRepository) ListEvents(ctx context.Context, jobID string, afterSeq int64) ([]JobEvent, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT seq, job_id, event_type, payload, created_at
		FROM build_job_events
		WHERE job_id = $1 AND seq > $2
		ORDER BY seq ASC`,
		jobID, afterSeq,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []JobEvent
	for rows.Next() {
		var ev JobEvent
		var pb []byte
		if err := rows.Scan(&ev.Seq, &ev.JobID, &ev.EventType, &pb, &ev.CreatedAt); err != nil {
			return nil, err
		}
		ev.Payload = json.RawMessage(pb)
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (p *PostgresRepository) CompleteJob(ctx context.Context, jobID, workerID, leaseToken string, res CompletionResult) (*Job, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	j, err := scanJob(tx.QueryRow(ctx, `
		WITH locked AS (SELECT job_id FROM build_jobs WHERE job_id=$1 FOR UPDATE)
		UPDATE build_jobs
		SET status = 'succeeded',
		    lease_token = '',
		    lease_expires_at = NULL,
		    build_hash = $4,
		    environment_digest = $5,
		    cache_hit = $6,
		    artifact_key = $7,
		    firmware_name = $8,
		    firmware_size = $9,
		    firmware_sha256 = $10,
		    flash_bytes = $11,
		    flash_max_bytes = $12,
		    ram_bytes = $13,
		    ram_max_bytes = $14,
		    compile_ms = $15,
		    log_tail = $16,
		    log_truncated = $17,
		    error_message = '',
		    finished_at = clock_timestamp(),
		    updated_at = clock_timestamp(),
		    link_mode = $18, partition_sha256 = $19,
		    core_version = COALESCE(NULLIF($20, ''), core_version)
		WHERE job_id = (SELECT job_id FROM locked) AND status = 'running' AND worker_id = $2 AND lease_token = $3
		  AND ($20 = '' OR core_version = '' OR core_version = $20)
		  AND lease_expires_at > clock_timestamp()
		RETURNING `+jobSelectCols,
		jobID, workerID, leaseToken,
		res.BuildHash, res.EnvironmentDigest, res.CacheHit,
		res.ArtifactKey, res.FirmwareName, res.FirmwareSize, res.FirmwareSHA256,
		res.FlashBytes, res.FlashMaxBytes, res.RAMBytes, res.RAMMaxBytes,
		res.CompileMS, res.LogTail, res.LogTruncated, res.LinkMode, res.PartitionSHA256, res.CoreVersion,
	))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrLeaseMismatch
		}
		return nil, err
	}

	if res.UpdateCacheIndex && res.BuildHash != "" && res.ArtifactKey != "" && res.FirmwareSHA256 != "" && res.FirmwareSize > 0 {
		tag, err := tx.Exec(ctx, `
			INSERT INTO artifact_cache_index (
				build_hash, base_fqbn, full_fqbn, arch_pool, environment_digest,
				artifact_key, firmware_name, firmware_size, firmware_sha256,
				flash_bytes, flash_max_bytes, ram_bytes, ram_max_bytes, link_mode, partition_sha256
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
			ON CONFLICT (build_hash) DO NOTHING`,
			res.BuildHash, j.BaseFQBN, j.FullFQBN, string(j.ArchPool), res.EnvironmentDigest,
			res.ArtifactKey, res.FirmwareName, res.FirmwareSize, res.FirmwareSHA256,
			res.FlashBytes, res.FlashMaxBytes, res.RAMBytes, res.RAMMaxBytes, res.LinkMode, res.PartitionSHA256,
		)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			var existKey, existSHA string
			var existSize int64
			if err := tx.QueryRow(ctx, `SELECT artifact_key, firmware_sha256, firmware_size FROM artifact_cache_index WHERE build_hash = $1`, res.BuildHash).
				Scan(&existKey, &existSHA, &existSize); err != nil {
				return nil, err
			}
			if existSHA != res.FirmwareSHA256 || existSize != res.FirmwareSize {
				return nil, fmt.Errorf("%w: build_hash=%s", ErrCacheConflict, res.BuildHash)
			}
			if existKey != res.ArtifactKey {
				// Same deterministic firmware SHA-256 & size published to a healthy recovery key
				// after disk/object corruption at the old key: advance cache pointer safely.
				if _, err := tx.Exec(ctx, `UPDATE artifact_cache_index SET artifact_key = $2, link_mode = $3 WHERE build_hash = $1`,
					res.BuildHash, res.ArtifactKey, res.LinkMode); err != nil {
					return nil, err
				}
			}
		}
	}

	if res.HealedFromKey != "" {
		healPayload, _ := marshalEventPayload(map[string]any{
			"old_key": res.HealedFromKey,
			"new_key": j.ArtifactKey,
			"sha256":  j.FirmwareSHA256,
		})
		if _, err := tx.Exec(ctx, `INSERT INTO build_job_events (job_id, event_type, payload) VALUES ($1, 'artifact_healed', $2)`,
			jobID, []byte(healPayload)); err != nil {
			return nil, err
		}
	}

	evPayload, _ := marshalEventPayload(successEventPayload(j))
	if _, err := tx.Exec(ctx, `INSERT INTO build_job_events (job_id, event_type, payload) VALUES ($1, 'succeeded', $2)`,
		jobID, []byte(evPayload)); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return j, nil
}

func (p *PostgresRepository) FailJob(ctx context.Context, jobID, workerID, leaseToken string, res FailureResult) (*Job, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock first, then check expiry and choose retry vs. failure in one statement.
	j, err := scanJob(tx.QueryRow(ctx, `
		WITH locked AS (SELECT job_id FROM build_jobs WHERE job_id=$1 FOR UPDATE)
		UPDATE build_jobs
		SET status = CASE WHEN $4 AND attempt < max_attempts THEN 'queued' ELSE 'failed' END,
		    worker_id = CASE WHEN $4 AND attempt < max_attempts THEN '' ELSE worker_id END,
		    lease_token = '',
		    lease_expires_at = NULL,
		    compile_ms = $5,
		    log_tail = $6,
		    log_truncated = $7,
		    error_message = $8,
		    finished_at = CASE WHEN $4 AND attempt < max_attempts THEN NULL ELSE clock_timestamp() END,
		    updated_at = clock_timestamp(),
		    reconcile_count = 0,
		    next_reconcile_at = NULL
		WHERE job_id = (SELECT job_id FROM locked) AND status = 'running' AND worker_id = $2 AND lease_token = $3
		  AND lease_expires_at > clock_timestamp()
		RETURNING `+jobSelectCols,
		jobID, workerID, leaseToken, res.Retryable, res.CompileMS, res.LogTail, res.LogTruncated, res.ErrorMessage,
	))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrLeaseMismatch
		}
		return nil, err
	}

	requeue := j.Status == StatusQueued
	eventType := "failed"
	if requeue {
		eventType = "requeued"
	}

	evPayload, _ := marshalEventPayload(map[string]any{
		"status":        j.Status,
		"attempt":       j.Attempt,
		"error_message": j.ErrorMessage,
	})
	if _, err := tx.Exec(ctx, `INSERT INTO build_job_events (job_id, event_type, payload) VALUES ($1, $2, $3)`,
		jobID, eventType, []byte(evPayload)); err != nil {
		return nil, err
	}
	if requeue {
		// Durable outbox safety net for retryable failures (next_retry_at=+5s so normal worker Nak
		// redelivers immediately while crashes/dropped Naks are still guaranteed to dispatch).
		if _, err := tx.Exec(ctx, `
			INSERT INTO job_dispatch_outbox (job_id, arch_pool, attempt, enqueued_at, next_retry_at)
			VALUES ($1, $2, $3, $4, $5)`,
			j.JobID, string(j.ArchPool), j.Attempt, j.UpdatedAt, j.UpdatedAt.Add(5*time.Second)); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return j, nil
}

func (p *PostgresRepository) CancelJob(ctx context.Context, jobID, reason string) (*Job, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	now := time.Now().UTC()
	j, err := scanJob(tx.QueryRow(ctx, `
		UPDATE build_jobs
		SET status = 'cancelled',
		    lease_token = '',
		    lease_expires_at = NULL,
		    error_message = $2,
		    finished_at = $3,
		    updated_at = $3
		WHERE job_id = $1 AND status IN ('queued', 'running')
		RETURNING `+jobSelectCols,
		jobID, reason, now,
	))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			var status string
			if err2 := tx.QueryRow(ctx, `SELECT status FROM build_jobs WHERE job_id = $1`, jobID).Scan(&status); err2 != nil {
				if errors.Is(err2, pgx.ErrNoRows) {
					return nil, ErrNotFound
				}
				return nil, err2
			}
			return nil, fmt.Errorf("%w: job %s is already terminal (%s)", ErrInvalidTransition, jobID, status)
		}
		return nil, err
	}

	if _, err := tx.Exec(ctx, `DELETE FROM job_dispatch_outbox WHERE job_id = $1`, jobID); err != nil {
		return nil, err
	}
	evPayload, _ := marshalEventPayload(map[string]any{"status": j.Status, "reason": reason})
	if _, err := tx.Exec(ctx, `INSERT INTO build_job_events (job_id, event_type, payload) VALUES ($1, 'cancelled', $2)`,
		jobID, []byte(evPayload)); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return j, nil
}

func (p *PostgresRepository) RecoverExpiredLeases(ctx context.Context, now time.Time, limit int) ([]RecoveryAction, error) {
	if limit <= 0 {
		limit = 100
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `
		SELECT job_id, arch_pool, attempt, max_attempts
		FROM build_jobs
		WHERE status = 'running' AND lease_expires_at <= $1
		ORDER BY lease_expires_at ASC
		LIMIT $2
		FOR UPDATE SKIP LOCKED`,
		now, limit,
	)
	if err != nil {
		return nil, err
	}
	type expiredRow struct {
		jobID       string
		archPool    boards.ArchPool
		attempt     int
		maxAttempts int
	}
	var expired []expiredRow
	for rows.Next() {
		var r expiredRow
		var poolStr string
		if err := rows.Scan(&r.jobID, &poolStr, &r.attempt, &r.maxAttempts); err != nil {
			rows.Close()
			return nil, err
		}
		r.archPool = boards.ArchPool(poolStr)
		expired = append(expired, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var actions []RecoveryAction
	for _, r := range expired {
		if r.attempt < r.maxAttempts {
			if _, err := tx.Exec(ctx, `
				UPDATE build_jobs
				SET status = 'queued', worker_id = '', lease_token = '', lease_expires_at = NULL,
				    error_message = 'worker lease expired; automatically requeued', updated_at = $2,
				    reconcile_count = 0, next_reconcile_at = NULL
				WHERE job_id = $1`, r.jobID, now); err != nil {
				return nil, err
			}
			ev, _ := marshalEventPayload(map[string]any{"status": "queued", "attempt": r.attempt, "reason": "lease_expired"})
			if _, err := tx.Exec(ctx, `INSERT INTO build_job_events (job_id, event_type, payload) VALUES ($1, 'requeued', $2)`,
				r.jobID, []byte(ev)); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO job_dispatch_outbox (job_id, arch_pool, attempt, enqueued_at, next_retry_at)
				VALUES ($1, $2, $3, $4, $4)`,
				r.jobID, string(r.archPool), r.attempt, now); err != nil {
				return nil, err
			}
			actions = append(actions, RecoveryAction{JobID: r.jobID, ArchPool: r.archPool, Attempt: r.attempt, Outcome: "requeued"})
		} else {
			if _, err := tx.Exec(ctx, `
				UPDATE build_jobs
				SET status = 'failed', worker_id = '', lease_token = '', lease_expires_at = NULL,
				    error_message = 'worker lease expired after max attempts', finished_at = $2, updated_at = $2
				WHERE job_id = $1`, r.jobID, now); err != nil {
				return nil, err
			}
			ev, _ := marshalEventPayload(map[string]any{"status": "failed", "attempt": r.attempt, "error_message": "worker lease expired after max attempts"})
			if _, err := tx.Exec(ctx, `INSERT INTO build_job_events (job_id, event_type, payload) VALUES ($1, 'failed', $2)`,
				r.jobID, []byte(ev)); err != nil {
				return nil, err
			}
			actions = append(actions, RecoveryAction{JobID: r.jobID, ArchPool: r.archPool, Attempt: r.attempt, Outcome: "exhausted_failed"})
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return actions, nil
}

func (p *PostgresRepository) LookupCache(ctx context.Context, buildHash string) (*ArtifactCacheEntry, error) {
	var e ArtifactCacheEntry
	var poolStr string
	err := p.pool.QueryRow(ctx, `
		SELECT build_hash, base_fqbn, full_fqbn, arch_pool, environment_digest,
		       artifact_key, firmware_name, firmware_size, firmware_sha256,
		       flash_bytes, flash_max_bytes, ram_bytes, ram_max_bytes, created_at, link_mode, partition_sha256
		FROM artifact_cache_index
		WHERE build_hash = $1`, buildHash,
	).Scan(
		&e.BuildHash, &e.BaseFQBN, &e.FullFQBN, &poolStr, &e.EnvironmentDigest,
		&e.ArtifactKey, &e.FirmwareName, &e.FirmwareSize, &e.FirmwareSHA256,
		&e.FlashBytes, &e.FlashMaxBytes, &e.RAMBytes, &e.RAMMaxBytes, &e.CreatedAt, &e.LinkMode, &e.PartitionSHA256,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	e.ArchPool = boards.ArchPool(poolStr)
	return &e, nil
}

func (p *PostgresRepository) PutCacheEntry(ctx context.Context, entry *ArtifactCacheEntry) error {
	if entry == nil || entry.BuildHash == "" {
		return errors.New("jobs: invalid cache entry")
	}
	tag, err := p.pool.Exec(ctx, `
		INSERT INTO artifact_cache_index (
			build_hash, base_fqbn, full_fqbn, arch_pool, environment_digest,
			artifact_key, firmware_name, firmware_size, firmware_sha256,
			flash_bytes, flash_max_bytes, ram_bytes, ram_max_bytes, link_mode, partition_sha256
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
		ON CONFLICT (build_hash) DO NOTHING`,
		entry.BuildHash, entry.BaseFQBN, entry.FullFQBN, string(entry.ArchPool), entry.EnvironmentDigest,
		entry.ArtifactKey, entry.FirmwareName, entry.FirmwareSize, entry.FirmwareSHA256,
		entry.FlashBytes, entry.FlashMaxBytes, entry.RAMBytes, entry.RAMMaxBytes, entry.LinkMode, entry.PartitionSHA256,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		existing, err := p.LookupCache(ctx, entry.BuildHash)
		if err != nil {
			return err
		}
		if existing.FirmwareSHA256 == entry.FirmwareSHA256 && existing.FirmwareSize == entry.FirmwareSize && existing.ArtifactKey == entry.ArtifactKey {
			return nil
		}
		return fmt.Errorf("%w: build_hash=%s", ErrCacheConflict, entry.BuildHash)
	}
	return nil
}

func (p *PostgresRepository) InvalidateCacheEntry(ctx context.Context, buildHash string) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM artifact_cache_index WHERE build_hash = $1`, buildHash)
	return err
}

func (p *PostgresRepository) InvalidateCacheEntryIfKey(ctx context.Context, buildHash, artifactKey string) (bool, error) {
	tag, err := p.pool.Exec(ctx, `DELETE FROM artifact_cache_index WHERE build_hash = $1 AND artifact_key = $2`, buildHash, artifactKey)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (p *PostgresRepository) QueueStats(ctx context.Context) (map[boards.ArchPool]PoolQueueStats, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT arch_pool, status, COUNT(*)
		FROM build_jobs
		WHERE status IN ('queued', 'running')
		GROUP BY arch_pool, status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[boards.ArchPool]PoolQueueStats)
	for rows.Next() {
		var poolStr, statusStr string
		var cnt int
		if err := rows.Scan(&poolStr, &statusStr, &cnt); err != nil {
			return nil, err
		}
		pool := boards.ArchPool(poolStr)
		st := out[pool]
		switch Status(statusStr) {
		case StatusQueued:
			st.Queued = cnt
		case StatusRunning:
			st.Running = cnt
		}
		out[pool] = st
	}
	return out, rows.Err()
}

func (p *PostgresRepository) QueuePosition(ctx context.Context, jobID string) (int, error) {
	var pos int
	err := p.pool.QueryRow(ctx, `
		SELECT (
			SELECT COUNT(*) + 1
			FROM build_jobs q
			WHERE q.status = 'queued'
			  AND q.arch_pool = target.arch_pool
			  AND (q.created_at < target.created_at OR (q.created_at = target.created_at AND q.job_id < target.job_id))
		)
		FROM build_jobs target
		WHERE target.job_id = $1 AND target.status = 'queued'`,
		jobID,
	).Scan(&pos)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil
		}
		return 0, err
	}
	return pos, nil
}

func (p *PostgresRepository) ListPendingOutbox(ctx context.Context, now time.Time, limit int) ([]OutboxEntry, error) {
	if limit <= 0 {
		limit = 100
	}
	// Prune stale outbox rows for jobs already claimed, cancelled, or completed.
	_, _ = p.pool.Exec(ctx, `
		DELETE FROM job_dispatch_outbox o
		USING build_jobs j
		WHERE o.job_id = j.job_id AND j.status <> 'queued'`)

	rows, err := p.pool.Query(ctx, `
		SELECT o.outbox_id, o.job_id, o.arch_pool, o.attempt, o.enqueued_at, o.publish_tries, j.core_version, j.base_fqbn
		FROM job_dispatch_outbox o
		JOIN build_jobs j ON j.job_id = o.job_id
		WHERE j.status = 'queued' AND o.next_retry_at <= $1
		ORDER BY o.next_retry_at ASC, o.outbox_id ASC
		LIMIT $2`,
		now, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutboxEntry
	for rows.Next() {
		var e OutboxEntry
		var poolStr string
		if err := rows.Scan(&e.OutboxID, &e.JobID, &poolStr, &e.Attempt, &e.EnqueuedAt, &e.PublishTries, &e.CoreVersion, &e.BaseFQBN); err != nil {
			return nil, err
		}
		e.ArchPool = boards.ArchPool(poolStr)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (p *PostgresRepository) MarkOutboxDispatched(ctx context.Context, outboxID int64) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM job_dispatch_outbox WHERE outbox_id = $1`, outboxID)
	return err
}

func (p *PostgresRepository) MarkOutboxDispatchedByJob(ctx context.Context, jobID string, attempt int) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM job_dispatch_outbox WHERE job_id = $1 AND attempt = $2`, jobID, attempt)
	return err
}

func (p *PostgresRepository) MarkOutboxFailed(ctx context.Context, outboxID int64, nextRetryAt time.Time, errMsg string) error {
	if len(errMsg) > 512 {
		errMsg = errMsg[:512]
	}
	_, err := p.pool.Exec(ctx, `
		UPDATE job_dispatch_outbox
		SET publish_tries = publish_tries + 1,
		    next_retry_at = $2,
		    last_error = $3
		WHERE outbox_id = $1`,
		outboxID, nextRetryAt, errMsg,
	)
	return err
}

func (p *PostgresRepository) ReconcileStaleQueuedJobs(ctx context.Context, staleAge time.Duration, now time.Time, limit int) (int, error) {
	if staleAge <= 0 {
		return 0, nil
	}
	if limit <= 0 {
		limit = 100
	}
	cutoff := now.Add(-staleAge)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		SELECT j.job_id, j.arch_pool, j.attempt, j.reconcile_count
		FROM build_jobs j
		WHERE j.status = 'queued'
		  AND (
		      (j.next_reconcile_at IS NULL AND j.updated_at <= $1)
		      OR (j.next_reconcile_at IS NOT NULL AND j.next_reconcile_at <= $2)
		  )
		  AND NOT EXISTS (
		      SELECT 1 FROM job_dispatch_outbox o WHERE o.job_id = j.job_id
		  )
		ORDER BY COALESCE(j.next_reconcile_at, j.updated_at) ASC
		LIMIT $3
		FOR UPDATE OF j SKIP LOCKED`,
		cutoff, now, limit,
	)
	if err != nil {
		return 0, err
	}
	type staleRow struct {
		jobID          string
		archPool       string
		attempt        int
		reconcileCount int
	}
	var stale []staleRow
	for rows.Next() {
		var r staleRow
		if err := rows.Scan(&r.jobID, &r.archPool, &r.attempt, &r.reconcileCount); err != nil {
			rows.Close()
			return 0, err
		}
		stale = append(stale, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(stale) == 0 {
		return 0, nil
	}
	for _, r := range stale {
		nextCount := r.reconcileCount + 1
		nextReconcileAt := now.Add(StaleQueuedReconcileBackoff(staleAge, nextCount))
		if _, err := tx.Exec(ctx, `
			UPDATE build_jobs
			SET updated_at = $2,
			    reconcile_count = $3,
			    next_reconcile_at = $4
			WHERE job_id = $1`,
			r.jobID, now, nextCount, nextReconcileAt); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO job_dispatch_outbox (job_id, arch_pool, attempt, enqueued_at, next_retry_at)
			VALUES ($1, $2, $3, $4, $4)`,
			r.jobID, r.archPool, r.attempt, now); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return len(stale), nil
}

func (p *PostgresRepository) CreateLibraryRequest(ctx context.Context, req *LibraryRequest) (*LibraryRequest, error) {
	if req == nil || strings.TrimSpace(req.LibraryName) == "" {
		return nil, fmt.Errorf("jobs: library_name is required")
	}
	status := req.Status
	if status == "" {
		status = "pending"
	}
	out := *req
	out.Status = status
	err := p.pool.QueryRow(ctx, `
		INSERT INTO library_requests
			(owner_id, client_ip, library_name, board_fqbn, core_version, repo_url, notes, contact, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id, created_at`,
		out.OwnerID, out.ClientIP, out.LibraryName, out.BoardFQBN, out.CoreVersion,
		out.RepoURL, out.Notes, out.Contact, out.Status,
	).Scan(&out.ID, &out.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (p *PostgresRepository) ListLibraryRequests(ctx context.Context, limit int) ([]*LibraryRequest, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	rows, err := p.pool.Query(ctx, `
		SELECT id, owner_id, client_ip, library_name, board_fqbn, core_version,
		       repo_url, notes, contact, status, created_at
		FROM library_requests
		ORDER BY created_at DESC, id DESC
		LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*LibraryRequest, 0, limit)
	for rows.Next() {
		var r LibraryRequest
		if err := rows.Scan(
			&r.ID, &r.OwnerID, &r.ClientIP, &r.LibraryName, &r.BoardFQBN, &r.CoreVersion,
			&r.RepoURL, &r.Notes, &r.Contact, &r.Status, &r.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, &r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
