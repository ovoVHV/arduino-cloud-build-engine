-- Nullable so old workers, backfill and existing facts stay valid.
ALTER TABLE analytics_build_facts ADD COLUMN IF NOT EXISTS compile_stages jsonb;
