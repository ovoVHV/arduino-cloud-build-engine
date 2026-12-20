-- Product Operations Center & Durable Analytics Schema (PostgreSQL 15+)
-- Fully idempotent migration. Survives build_jobs 7-day GC, Worker restarts, and API restarts.
-- Privacy-by-design: never stores user source code, serial output, credentials, or raw IPs.

CREATE TABLE IF NOT EXISTS analytics_meta (
    key         TEXT PRIMARY KEY,
    value       TEXT NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO analytics_meta (key, value)
VALUES ('analytics_started_at', to_char(NOW() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'))
ON CONFLICT (key) DO NOTHING;

-- Anonymous visitor ledger (de-identified long-term cohort anchor; browser-scoped ID, not natural person count)
CREATE TABLE IF NOT EXISTS analytics_visitors (
    visitor_id              TEXT PRIMARY KEY,
    traffic_class           TEXT NOT NULL DEFAULT 'external',
    first_seen_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_seen_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    first_seen_day          DATE NOT NULL,
    last_active_day         DATE NOT NULL,
    first_channel           TEXT NOT NULL DEFAULT 'unknown',
    first_source            TEXT NOT NULL DEFAULT '',
    first_medium            TEXT NOT NULL DEFAULT '',
    first_campaign          TEXT NOT NULL DEFAULT '',
    first_referrer_domain   TEXT NOT NULL DEFAULT '',
    device_type             TEXT NOT NULL DEFAULT 'unknown',
    os_family               TEXT NOT NULL DEFAULT 'unknown',
    browser_family          TEXT NOT NULL DEFAULT 'unknown',
    supports_webserial      BOOLEAN,
    supports_webusb         BOOLEAN,
    total_sessions          INTEGER NOT NULL DEFAULT 0,
    total_pageviews         INTEGER NOT NULL DEFAULT 0,
    total_builds            INTEGER NOT NULL DEFAULT 0,
    total_success_builds    INTEGER NOT NULL DEFAULT 0,
    total_downloads         INTEGER NOT NULL DEFAULT 0,
    total_flashes           INTEGER NOT NULL DEFAULT 0,
    first_build_success_sec INTEGER,
    current_streak_days     INTEGER NOT NULL DEFAULT 1,
    max_streak_days         INTEGER NOT NULL DEFAULT 1
);

CREATE INDEX IF NOT EXISTS idx_analytics_visitors_first_day
    ON analytics_visitors (first_seen_day, traffic_class);
CREATE INDEX IF NOT EXISTS idx_analytics_visitors_last_day
    ON analytics_visitors (last_active_day, traffic_class);

-- Daily visitor activity set: exact DAU/WAU/MAU, multi-day UV, cohort retention, streaks, and churn
-- without ever summing daily UV. All dates use Beijing time (Asia/Shanghai).
CREATE TABLE IF NOT EXISTS analytics_visitor_days (
    bj_day              DATE NOT NULL,
    visitor_id          TEXT NOT NULL,
    traffic_class       TEXT NOT NULL DEFAULT 'external',
    channel             TEXT NOT NULL DEFAULT 'unknown',
    device_type         TEXT NOT NULL DEFAULT 'unknown',
    os_family           TEXT NOT NULL DEFAULT 'unknown',
    browser_family      TEXT NOT NULL DEFAULT 'unknown',
    pageviews           INTEGER NOT NULL DEFAULT 0,
    sessions            INTEGER NOT NULL DEFAULT 0,
    duration_sec        INTEGER NOT NULL DEFAULT 0,
    opened_editor       BOOLEAN NOT NULL DEFAULT FALSE,
    edited_code         BOOLEAN NOT NULL DEFAULT FALSE,
    selected_board      BOOLEAN NOT NULL DEFAULT FALSE,
    builds              INTEGER NOT NULL DEFAULT 0,
    build_successes     INTEGER NOT NULL DEFAULT 0,
    build_failures      INTEGER NOT NULL DEFAULT 0,
    downloads           INTEGER NOT NULL DEFAULT 0,
    connect_devices     INTEGER NOT NULL DEFAULT 0,
    flash_starts        INTEGER NOT NULL DEFAULT 0,
    flash_successes     INTEGER NOT NULL DEFAULT 0,
    flash_failures      INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (bj_day, visitor_id)
);

CREATE INDEX IF NOT EXISTS idx_analytics_visitor_days_visitor
    ON analytics_visitor_days (visitor_id, bj_day);
CREATE INDEX IF NOT EXISTS idx_analytics_visitor_days_day_tc
    ON analytics_visitor_days (bj_day, traffic_class);

-- Anonymous browser session records (limited retention: default 90 days)
CREATE TABLE IF NOT EXISTS analytics_sessions (
    session_id          TEXT PRIMARY KEY,
    visitor_id          TEXT NOT NULL,
    owner_hash          TEXT NOT NULL DEFAULT '',
    traffic_class       TEXT NOT NULL DEFAULT 'external',
    bj_day              DATE NOT NULL,
    started_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_event_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    duration_sec        INTEGER NOT NULL DEFAULT 0,
    pageviews           INTEGER NOT NULL DEFAULT 0,
    channel             TEXT NOT NULL DEFAULT 'unknown',
    utm_source          TEXT NOT NULL DEFAULT '',
    utm_medium          TEXT NOT NULL DEFAULT '',
    utm_campaign        TEXT NOT NULL DEFAULT '',
    utm_content         TEXT NOT NULL DEFAULT '',
    referrer_domain     TEXT NOT NULL DEFAULT '',
    device_type         TEXT NOT NULL DEFAULT 'unknown',
    os_family           TEXT NOT NULL DEFAULT 'unknown',
    browser_family      TEXT NOT NULL DEFAULT 'unknown',
    supports_webserial  BOOLEAN,
    supports_webusb     BOOLEAN,
    furthest_stage      SMALLINT NOT NULL DEFAULT 1,
    did_download        BOOLEAN NOT NULL DEFAULT FALSE,
    did_connect         BOOLEAN NOT NULL DEFAULT FALSE,
    did_flash_start     BOOLEAN NOT NULL DEFAULT FALSE,
    did_flash_ok        BOOLEAN NOT NULL DEFAULT FALSE,
    did_flash_fail      BOOLEAN NOT NULL DEFAULT FALSE
);

CREATE INDEX IF NOT EXISTS idx_analytics_sessions_day_tc
    ON analytics_sessions (bj_day, traffic_class);
CREATE INDEX IF NOT EXISTS idx_analytics_sessions_owner
    ON analytics_sessions (owner_hash, last_event_at DESC)
    WHERE owner_hash <> '';
CREATE INDEX IF NOT EXISTS idx_analytics_sessions_visitor
    ON analytics_sessions (visitor_id, started_at DESC);

-- Idempotent raw behavioral telemetry events (limited retention: default 90 days)
CREATE TABLE IF NOT EXISTS analytics_events (
    event_id        TEXT PRIMARY KEY,
    occurred_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    bj_day          DATE NOT NULL,
    bj_hour         TIMESTAMPTZ NOT NULL,
    visitor_id      TEXT NOT NULL,
    session_id      TEXT NOT NULL DEFAULT '',
    owner_hash      TEXT NOT NULL DEFAULT '',
    traffic_class   TEXT NOT NULL DEFAULT 'external',
    source          TEXT NOT NULL DEFAULT 'web',
    event_name      TEXT NOT NULL,
    board_fqbn      TEXT NOT NULL DEFAULT '',
    core_version    TEXT NOT NULL DEFAULT '',
    job_id          TEXT NOT NULL DEFAULT '',
    meta            JSONB NOT NULL DEFAULT '{}'::jsonb
);

CREATE INDEX IF NOT EXISTS idx_analytics_events_day_name
    ON analytics_events (bj_day, event_name, traffic_class);
CREATE INDEX IF NOT EXISTS idx_analytics_events_occurred
    ON analytics_events (occurred_at);
CREATE INDEX IF NOT EXISTS idx_analytics_events_job
    ON analytics_events (job_id)
    WHERE job_id <> '';

-- Long-term de-identified authoritative build facts (SURVIVES build_jobs 7-day GC & Worker restarts!)
-- Zero source files, zero full logs, zero raw IPs or raw session tokens.
CREATE TABLE IF NOT EXISTS analytics_build_facts (
    job_id              TEXT PRIMARY KEY,
    created_at          TIMESTAMPTZ NOT NULL,
    finished_at         TIMESTAMPTZ,
    bj_day              DATE NOT NULL,
    bj_hour             TIMESTAMPTZ NOT NULL,
    visitor_id          TEXT NOT NULL DEFAULT '',
    owner_hash          TEXT NOT NULL DEFAULT '',
    traffic_class       TEXT NOT NULL DEFAULT 'external',
    base_fqbn           TEXT NOT NULL,
    full_fqbn           TEXT NOT NULL,
    arch_pool           TEXT NOT NULL,
    core_version        TEXT NOT NULL DEFAULT '',
    options_summary     TEXT NOT NULL DEFAULT '',
    status              TEXT NOT NULL,
    no_cache            BOOLEAN NOT NULL DEFAULT FALSE,
    cache_hit           BOOLEAN NOT NULL DEFAULT FALSE,
    standard_link       BOOLEAN NOT NULL DEFAULT FALSE,
    link_mode           TEXT NOT NULL DEFAULT '',
    link_reason         TEXT NOT NULL DEFAULT '',
    pch_class           TEXT NOT NULL DEFAULT '',
    compile_ms          INTEGER NOT NULL DEFAULT 0,
    queue_ms            INTEGER NOT NULL DEFAULT 0,
    e2e_ms              INTEGER NOT NULL DEFAULT 0,
    prepare_ms          INTEGER NOT NULL DEFAULT 0,
    gate_ms             INTEGER NOT NULL DEFAULT 0,
    publish_ms          INTEGER NOT NULL DEFAULT 0,
    firmware_size       INTEGER NOT NULL DEFAULT 0,
    flash_bytes         INTEGER NOT NULL DEFAULT 0,
    ram_bytes           INTEGER NOT NULL DEFAULT 0,
    libraries           TEXT[] NOT NULL DEFAULT '{}',
    failure_category    TEXT NOT NULL DEFAULT '',
    missing_header      TEXT NOT NULL DEFAULT '',
    error_fingerprint   TEXT NOT NULL DEFAULT '',
    downloaded          BOOLEAN NOT NULL DEFAULT FALSE,
    download_count      INTEGER NOT NULL DEFAULT 0,
    flash_started       BOOLEAN NOT NULL DEFAULT FALSE,
    flash_succeeded     BOOLEAN NOT NULL DEFAULT FALSE,
    flash_failed        BOOLEAN NOT NULL DEFAULT FALSE,
    device_type         TEXT NOT NULL DEFAULT 'unknown',
    os_family           TEXT NOT NULL DEFAULT 'unknown',
    browser_family      TEXT NOT NULL DEFAULT 'unknown',
    channel             TEXT NOT NULL DEFAULT 'unknown',
    backfilled          BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_analytics_build_facts_day_tc
    ON analytics_build_facts (bj_day, traffic_class);
CREATE INDEX IF NOT EXISTS idx_analytics_build_facts_board
    ON analytics_build_facts (base_fqbn, core_version, bj_day);
CREATE INDEX IF NOT EXISTS idx_analytics_build_facts_fail
    ON analytics_build_facts (bj_day, failure_category, missing_header)
    WHERE status = 'failed';
CREATE INDEX IF NOT EXISTS idx_analytics_build_facts_libs
    ON analytics_build_facts USING GIN (libraries);
CREATE INDEX IF NOT EXISTS idx_analytics_build_facts_owner
    ON analytics_build_facts (owner_hash, created_at DESC)
    WHERE owner_hash <> '';

-- Pre-aggregated hourly & daily rollups (permanent long-term storage, safe after raw events prune)
CREATE TABLE IF NOT EXISTS analytics_hourly_rollups (
    bj_hour             TIMESTAMPTZ NOT NULL,
    traffic_class       TEXT NOT NULL,
    pageviews           INTEGER NOT NULL DEFAULT 0,
    builds              INTEGER NOT NULL DEFAULT 0,
    build_successes     INTEGER NOT NULL DEFAULT 0,
    build_failures      INTEGER NOT NULL DEFAULT 0,
    build_cancelled     INTEGER NOT NULL DEFAULT 0,
    cache_hits          INTEGER NOT NULL DEFAULT 0,
    split_links         INTEGER NOT NULL DEFAULT 0,
    downloads           INTEGER NOT NULL DEFAULT 0,
    flash_starts        INTEGER NOT NULL DEFAULT 0,
    flash_successes     INTEGER NOT NULL DEFAULT 0,
    total_compile_ms    BIGINT NOT NULL DEFAULT 0,
    total_queue_ms      BIGINT NOT NULL DEFAULT 0,
    total_e2e_ms        BIGINT NOT NULL DEFAULT 0,
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (bj_hour, traffic_class)
);

CREATE TABLE IF NOT EXISTS analytics_daily_rollups (
    bj_day              DATE NOT NULL,
    traffic_class       TEXT NOT NULL,
    uv                  INTEGER NOT NULL DEFAULT 0,
    pageviews           INTEGER NOT NULL DEFAULT 0,
    sessions            INTEGER NOT NULL DEFAULT 0,
    new_visitors        INTEGER NOT NULL DEFAULT 0,
    returning_visitors  INTEGER NOT NULL DEFAULT 0,
    active_builders     INTEGER NOT NULL DEFAULT 0,
    builds              INTEGER NOT NULL DEFAULT 0,
    build_successes     INTEGER NOT NULL DEFAULT 0,
    build_failures      INTEGER NOT NULL DEFAULT 0,
    build_cancelled     INTEGER NOT NULL DEFAULT 0,
    cache_hits          INTEGER NOT NULL DEFAULT 0,
    split_links         INTEGER NOT NULL DEFAULT 0,
    downloads           INTEGER NOT NULL DEFAULT 0,
    flash_starts        INTEGER NOT NULL DEFAULT 0,
    flash_successes     INTEGER NOT NULL DEFAULT 0,
    flash_failures      INTEGER NOT NULL DEFAULT 0,
    total_compile_ms    BIGINT NOT NULL DEFAULT 0,
    p50_compile_ms      INTEGER NOT NULL DEFAULT 0,
    p95_compile_ms      INTEGER NOT NULL DEFAULT 0,
    p99_compile_ms      INTEGER NOT NULL DEFAULT 0,
    p95_queue_ms        INTEGER NOT NULL DEFAULT 0,
    p95_e2e_ms          INTEGER NOT NULL DEFAULT 0,
    survey_count        INTEGER NOT NULL DEFAULT 0,
    lib_request_count   INTEGER NOT NULL DEFAULT 0,
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (bj_day, traffic_class)
);

-- Durable Worker telemetry & host health history (fixes Worker restart data loss!)
CREATE TABLE IF NOT EXISTS analytics_worker_samples (
    id                      BIGSERIAL PRIMARY KEY,
    sampled_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    bj_day                  DATE NOT NULL,
    worker_id               TEXT NOT NULL DEFAULT 'worker',
    cpu_pct                 REAL NOT NULL DEFAULT 0,
    mem_pct                 REAL NOT NULL DEFAULT 0,
    free_mib                INTEGER NOT NULL DEFAULT 0,
    disk_used_pct           REAL NOT NULL DEFAULT 0,
    shm_used_mb             INTEGER NOT NULL DEFAULT 0,
    slot_limit              INTEGER NOT NULL DEFAULT 0,
    slot_max                INTEGER NOT NULL DEFAULT 0,
    queue_depth             INTEGER NOT NULL DEFAULT 0,
    running_jobs            INTEGER NOT NULL DEFAULT 0,
    pg_ok                   BOOLEAN NOT NULL DEFAULT TRUE,
    nats_ok                 BOOLEAN NOT NULL DEFAULT TRUE,
    cache_total_bytes       BIGINT NOT NULL DEFAULT 0,
    cache_reclaimed_bytes   BIGINT NOT NULL DEFAULT 0,
    pressure_reason         TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_analytics_worker_samples_ts
    ON analytics_worker_samples (sampled_at DESC);

-- Durable GC & cache reclamation audit history
CREATE TABLE IF NOT EXISTS analytics_gc_runs (
    id                  BIGSERIAL PRIMARY KEY,
    ran_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    source              TEXT NOT NULL DEFAULT 'acbe-gc',
    dry_run             BOOLEAN NOT NULL DEFAULT FALSE,
    jobs_deleted        BIGINT NOT NULL DEFAULT 0,
    cache_deleted       BIGINT NOT NULL DEFAULT 0,
    events_deleted      BIGINT NOT NULL DEFAULT 0,
    sessions_deleted    BIGINT NOT NULL DEFAULT 0,
    bytes_reclaimed     BIGINT NOT NULL DEFAULT 0,
    kept_bytes          BIGINT NOT NULL DEFAULT 0,
    duration_ms         INTEGER NOT NULL DEFAULT 0,
    notes               TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_analytics_gc_runs_ts
    ON analytics_gc_runs (ran_at DESC);

-- Durable system anomaly / error events (OOM, worker crash recovery, BoM drift, cache corruption)
CREATE TABLE IF NOT EXISTS analytics_system_events (
    id          BIGSERIAL PRIMARY KEY,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    severity    TEXT NOT NULL DEFAULT 'warn',
    component   TEXT NOT NULL DEFAULT 'worker',
    event_code  TEXT NOT NULL DEFAULT '',
    summary     TEXT NOT NULL DEFAULT '',
    details     JSONB NOT NULL DEFAULT '{}'::jsonb
);

CREATE INDEX IF NOT EXISTS idx_analytics_system_events_ts
    ON analytics_system_events (occurred_at DESC);

-- Traffic class column on build_jobs (for authoritative server tagging going forward)
ALTER TABLE build_jobs ADD COLUMN IF NOT EXISTS traffic_class TEXT NOT NULL DEFAULT 'external';
ALTER TABLE build_jobs ADD COLUMN IF NOT EXISTS visitor_id TEXT NOT NULL DEFAULT '';
ALTER TABLE build_jobs ADD COLUMN IF NOT EXISTS request_channel TEXT NOT NULL DEFAULT 'unknown';
ALTER TABLE build_jobs ADD COLUMN IF NOT EXISTS request_device TEXT NOT NULL DEFAULT 'unknown';
ALTER TABLE build_jobs ADD COLUMN IF NOT EXISTS request_os TEXT NOT NULL DEFAULT 'unknown';
ALTER TABLE build_jobs ADD COLUMN IF NOT EXISTS request_browser TEXT NOT NULL DEFAULT 'unknown';

-- Upgrade library_requests with dedupe normalization, priority, notes, traffic class
ALTER TABLE library_requests ADD COLUMN IF NOT EXISTS normalized_key TEXT NOT NULL DEFAULT '';
ALTER TABLE library_requests ADD COLUMN IF NOT EXISTS priority TEXT NOT NULL DEFAULT 'medium';
ALTER TABLE library_requests ADD COLUMN IF NOT EXISTS admin_notes TEXT NOT NULL DEFAULT '';
ALTER TABLE library_requests ADD COLUMN IF NOT EXISTS traffic_class TEXT NOT NULL DEFAULT 'external';
ALTER TABLE library_requests ADD COLUMN IF NOT EXISTS merged_into_id BIGINT;
ALTER TABLE library_requests ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW();
UPDATE library_requests SET normalized_key = lower(regexp_replace(trim(library_name), '[^a-zA-Z0-9]+', '', 'g')) WHERE normalized_key = '';

-- Upgrade studio_survey with triage workflow, category, notes, priority, traffic class
ALTER TABLE studio_survey ADD COLUMN IF NOT EXISTS status TEXT NOT NULL DEFAULT 'new';
ALTER TABLE studio_survey ADD COLUMN IF NOT EXISTS priority TEXT NOT NULL DEFAULT 'medium';
ALTER TABLE studio_survey ADD COLUMN IF NOT EXISTS category TEXT NOT NULL DEFAULT 'general';
ALTER TABLE studio_survey ADD COLUMN IF NOT EXISTS admin_notes TEXT NOT NULL DEFAULT '';
ALTER TABLE studio_survey ADD COLUMN IF NOT EXISTS traffic_class TEXT NOT NULL DEFAULT 'external';
ALTER TABLE studio_survey ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW();

-- Unified Product Demand Backlog (merges survey demands, board requests, library gaps, custom operator items)
CREATE TABLE IF NOT EXISTS ops_demand_items (
    id                  BIGSERIAL PRIMARY KEY,
    title               TEXT NOT NULL,
    demand_type         TEXT NOT NULL DEFAULT 'feature',
    category            TEXT NOT NULL DEFAULT 'general',
    status              TEXT NOT NULL DEFAULT 'pending',
    priority            TEXT NOT NULL DEFAULT 'medium',
    source_kind         TEXT NOT NULL DEFAULT 'manual',
    source_ref          TEXT NOT NULL DEFAULT '',
    votes_count         INTEGER NOT NULL DEFAULT 1,
    affected_users      INTEGER NOT NULL DEFAULT 1,
    commercial_impact   SMALLINT NOT NULL DEFAULT 3 CHECK (commercial_impact BETWEEN 1 AND 5),
    effort_score        SMALLINT NOT NULL DEFAULT 3 CHECK (effort_score BETWEEN 1 AND 5),
    admin_notes         TEXT NOT NULL DEFAULT '',
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_ops_demand_items_status
    ON ops_demand_items (status, updated_at DESC);

-- Saved UTM promotion links created in the Traffic Sources module
CREATE TABLE IF NOT EXISTS ops_utm_links (
    id              BIGSERIAL PRIMARY KEY,
    label           TEXT NOT NULL,
    channel         TEXT NOT NULL DEFAULT 'utm_custom',
    utm_source      TEXT NOT NULL,
    utm_medium      TEXT NOT NULL DEFAULT '',
    utm_campaign    TEXT NOT NULL DEFAULT '',
    utm_content     TEXT NOT NULL DEFAULT '',
    target_path     TEXT NOT NULL DEFAULT '/',
    full_url        TEXT NOT NULL,
    notes           TEXT NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Editable commercial modeling assumptions (strictly separated from real metrics!)
CREATE TABLE IF NOT EXISTS ops_commercial_config (
    id                          SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    monthly_server_cost_cny     NUMERIC(10,2) NOT NULL DEFAULT 150.00,
    monthly_extra_cost_cny      NUMERIC(10,2) NOT NULL DEFAULT 30.00,
    pro_monthly_price_cny       NUMERIC(10,2) NOT NULL DEFAULT 19.00,
    expected_conversion_pct     NUMERIC(5,2) NOT NULL DEFAULT 3.00,
    target_monthly_revenue_cny  NUMERIC(10,2) NOT NULL DEFAULT 3000.00,
    heavy_user_min_builds       INTEGER NOT NULL DEFAULT 15,
    frequent_user_min_days      INTEGER NOT NULL DEFAULT 3,
    updated_at                  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO ops_commercial_config (id) VALUES (1) ON CONFLICT (id) DO NOTHING;

-- Admin audit trail for operational actions (status updates, deletions, config edits)
CREATE TABLE IF NOT EXISTS ops_audit_log (
    id          BIGSERIAL PRIMARY KEY,
    acted_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    actor       TEXT NOT NULL DEFAULT 'admin',
    action      TEXT NOT NULL,
    target_type TEXT NOT NULL,
    target_id   TEXT NOT NULL DEFAULT '',
    summary     TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_ops_audit_log_ts
    ON ops_audit_log (acted_at DESC);
