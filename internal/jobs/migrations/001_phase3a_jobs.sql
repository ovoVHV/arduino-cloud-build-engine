-- Phase-3A Control Plane Schema (PostgreSQL 15+)
-- Idempotent migration for distributed build jobs, durable SSE events, and immutable artifact cache index.

CREATE TABLE IF NOT EXISTS build_jobs (
    job_id              TEXT PRIMARY KEY,
    idempotency_key     TEXT,
    owner_id            TEXT NOT NULL DEFAULT '',
    request_hash        TEXT NOT NULL DEFAULT '',
    base_fqbn           TEXT NOT NULL,
    full_fqbn           TEXT NOT NULL,
    arch_pool           TEXT NOT NULL,
    core_version        TEXT NOT NULL DEFAULT '',
    board_options       JSONB NOT NULL DEFAULT '{}'::jsonb,
    source_files        JSONB NOT NULL,
    no_cache            BOOLEAN NOT NULL DEFAULT FALSE,
    standard_link       BOOLEAN NOT NULL DEFAULT FALSE,
    link_mode           TEXT NOT NULL DEFAULT '',
    status              TEXT NOT NULL CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'cancelled')),
    attempt             INTEGER NOT NULL DEFAULT 0,
    max_attempts        INTEGER NOT NULL DEFAULT 3 CHECK (max_attempts >= 1),
    worker_id           TEXT NOT NULL DEFAULT '',
    lease_token         TEXT NOT NULL DEFAULT '',
    lease_expires_at    TIMESTAMPTZ,
    build_hash          TEXT NOT NULL DEFAULT '',
    environment_digest  TEXT NOT NULL DEFAULT '',
    cache_hit           BOOLEAN NOT NULL DEFAULT FALSE,
    artifact_key        TEXT NOT NULL DEFAULT '',
    firmware_name       TEXT NOT NULL DEFAULT '',
    firmware_size       BIGINT NOT NULL DEFAULT 0,
    firmware_sha256     TEXT NOT NULL DEFAULT '',
    flash_bytes         BIGINT NOT NULL DEFAULT 0,
    flash_max_bytes     BIGINT NOT NULL DEFAULT 0,
    ram_bytes           BIGINT NOT NULL DEFAULT 0,
    ram_max_bytes       BIGINT NOT NULL DEFAULT 0,
    compile_ms          BIGINT NOT NULL DEFAULT 0,
    log_tail            TEXT NOT NULL DEFAULT '',
    log_truncated       BOOLEAN NOT NULL DEFAULT FALSE,
    error_message       TEXT NOT NULL DEFAULT '',
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    started_at          TIMESTAMPTZ,
    finished_at         TIMESTAMPTZ,
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    reconcile_count     INTEGER NOT NULL DEFAULT 0,
    next_reconcile_at   TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_build_jobs_recovery
    ON build_jobs (status, lease_expires_at)
    WHERE status = 'running';

CREATE INDEX IF NOT EXISTS idx_build_jobs_pool_status
    ON build_jobs (arch_pool, status, created_at);

CREATE TABLE IF NOT EXISTS build_job_events (
    seq         BIGSERIAL PRIMARY KEY,
    job_id      TEXT NOT NULL REFERENCES build_jobs(job_id) ON DELETE CASCADE,
    event_type  TEXT NOT NULL,
    payload     JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_build_job_events_job_seq
    ON build_job_events (job_id, seq);

CREATE TABLE IF NOT EXISTS artifact_cache_index (
    build_hash          TEXT PRIMARY KEY,
    base_fqbn           TEXT NOT NULL,
    full_fqbn           TEXT NOT NULL,
    arch_pool           TEXT NOT NULL,
    environment_digest  TEXT NOT NULL,
    artifact_key        TEXT NOT NULL,
    firmware_name       TEXT NOT NULL,
    firmware_size       BIGINT NOT NULL CHECK (firmware_size > 0),
    firmware_sha256     TEXT NOT NULL,
    flash_bytes         BIGINT NOT NULL DEFAULT 0,
    flash_max_bytes     BIGINT NOT NULL DEFAULT 0,
    ram_bytes           BIGINT NOT NULL DEFAULT 0,
    ram_max_bytes       BIGINT NOT NULL DEFAULT 0,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Transactional outbox for reliable at-least-once dispatch onto NATS JetStream.
-- Rows are written inside the same transaction that transitions build_jobs to 'queued'
-- (CreateJob, RecoverExpiredLeases, retryable FailJob) and deleted upon dispatch, claim, or cancel.
CREATE TABLE IF NOT EXISTS job_dispatch_outbox (
    outbox_id      BIGSERIAL PRIMARY KEY,
    job_id         TEXT NOT NULL REFERENCES build_jobs(job_id) ON DELETE CASCADE,
    arch_pool      TEXT NOT NULL,
    attempt        INTEGER NOT NULL DEFAULT 0,
    enqueued_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    publish_tries  INTEGER NOT NULL DEFAULT 0,
    next_retry_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_error     TEXT NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_job_dispatch_outbox_pending
    ON job_dispatch_outbox (next_retry_at, outbox_id);

-- Idempotent column upgrades for existing Phase-3A deployments: per-job backoff state
-- for stale-queued reconciliation so normal queue backlogs do not trigger periodic floods.
ALTER TABLE build_jobs ADD COLUMN IF NOT EXISTS reconcile_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE build_jobs ADD COLUMN IF NOT EXISTS next_reconcile_at TIMESTAMPTZ;
ALTER TABLE build_jobs ADD COLUMN IF NOT EXISTS owner_id TEXT NOT NULL DEFAULT '';
ALTER TABLE build_jobs ADD COLUMN IF NOT EXISTS request_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE build_jobs ADD COLUMN IF NOT EXISTS standard_link BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE build_jobs ADD COLUMN IF NOT EXISTS link_mode TEXT NOT NULL DEFAULT '';
ALTER TABLE artifact_cache_index ADD COLUMN IF NOT EXISTS link_mode TEXT NOT NULL DEFAULT '';
ALTER TABLE build_jobs ADD COLUMN IF NOT EXISTS partition_sha256 TEXT NOT NULL DEFAULT '';
ALTER TABLE artifact_cache_index ADD COLUMN IF NOT EXISTS partition_sha256 TEXT NOT NULL DEFAULT '';
ALTER TABLE build_jobs ADD COLUMN IF NOT EXISTS core_version TEXT NOT NULL DEFAULT '';

-- Replace legacy global idempotency constraint with per-owner scoped uniqueness.
ALTER TABLE build_jobs DROP CONSTRAINT IF EXISTS build_jobs_idempotency_key_key;
CREATE UNIQUE INDEX IF NOT EXISTS idx_build_jobs_owner_idempotency
    ON build_jobs (owner_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_build_jobs_owner_active
    ON build_jobs (owner_id, status)
    WHERE status IN ('queued', 'running');

CREATE INDEX IF NOT EXISTS idx_build_jobs_stale_queued
    ON build_jobs (status, next_reconcile_at, updated_at)
    WHERE status = 'queued';

-- Instant SSE push notification on every committed build_job_events row (sub-5ms delivery).
CREATE OR REPLACE FUNCTION notify_build_job_event() RETURNS trigger AS $$
BEGIN
    PERFORM pg_notify('acbe_job_events', NEW.job_id);
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_notify_build_job_event ON build_job_events;
CREATE TRIGGER trg_notify_build_job_event
    AFTER INSERT ON build_job_events
    FOR EACH ROW EXECUTE FUNCTION notify_build_job_event();

-- User-submitted third-party library compatibility requests from the Web IDE.
CREATE TABLE IF NOT EXISTS library_requests (
    id            BIGSERIAL PRIMARY KEY,
    owner_id      TEXT NOT NULL DEFAULT '',
    client_ip     TEXT NOT NULL DEFAULT '',
    library_name  TEXT NOT NULL,
    board_fqbn    TEXT NOT NULL DEFAULT '',
    core_version  TEXT NOT NULL DEFAULT '',
    repo_url      TEXT NOT NULL DEFAULT '',
    notes         TEXT NOT NULL DEFAULT '',
    contact       TEXT NOT NULL DEFAULT '',
    status        TEXT NOT NULL DEFAULT 'pending',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_library_requests_created_at
    ON library_requests (created_at DESC);
