-- Safe, targeted rollback script for 004_product_ops_analytics.sql.
-- Drops ONLY the newly added Product Operations Center tables & optional columns,
-- leaving ALL core build_jobs, build_job_events, artifact_cache_index, studio_survey,
-- library_requests, and ops_sessions data 100% intact!
--
-- Usage (after stopping acbe-worker and rolling back binaries to previous commit):
--   sudo -u postgres psql -d acbe -f deploy/scripts/rollback-ops-analytics.sql

BEGIN;

DROP TABLE IF EXISTS ops_audit_log;
DROP TABLE IF EXISTS ops_commercial_config;
DROP TABLE IF EXISTS ops_utm_links;
DROP TABLE IF EXISTS ops_demand_items;
DROP TABLE IF EXISTS analytics_system_events;
DROP TABLE IF EXISTS analytics_gc_runs;
DROP TABLE IF EXISTS analytics_worker_samples;
DROP TABLE IF EXISTS analytics_daily_rollups;
DROP TABLE IF EXISTS analytics_hourly_rollups;
DROP TABLE IF EXISTS analytics_build_facts;
DROP TABLE IF EXISTS analytics_events;
DROP TABLE IF EXISTS analytics_sessions;
DROP TABLE IF EXISTS analytics_visitor_days;
DROP TABLE IF EXISTS analytics_visitors;
DROP TABLE IF EXISTS analytics_meta;

ALTER TABLE build_jobs
    DROP COLUMN IF EXISTS traffic_class,
    DROP COLUMN IF EXISTS visitor_id,
    DROP COLUMN IF EXISTS request_channel,
    DROP COLUMN IF EXISTS request_device,
    DROP COLUMN IF EXISTS request_os,
    DROP COLUMN IF EXISTS request_browser;

ALTER TABLE library_requests
    DROP COLUMN IF EXISTS normalized_key,
    DROP COLUMN IF EXISTS priority,
    DROP COLUMN IF EXISTS admin_notes,
    DROP COLUMN IF EXISTS traffic_class,
    DROP COLUMN IF EXISTS merged_into_id,
    DROP COLUMN IF EXISTS updated_at;

ALTER TABLE studio_survey
    DROP COLUMN IF EXISTS status,
    DROP COLUMN IF EXISTS priority,
    DROP COLUMN IF EXISTS category,
    DROP COLUMN IF EXISTS admin_notes,
    DROP COLUMN IF EXISTS traffic_class,
    DROP COLUMN IF EXISTS updated_at;

COMMIT;
