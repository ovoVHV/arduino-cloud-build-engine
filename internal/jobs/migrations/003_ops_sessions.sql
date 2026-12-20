CREATE TABLE IF NOT EXISTS ops_sessions (
    token_digest BYTEA PRIMARY KEY,
    expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ops_sessions_expiry ON ops_sessions (expires_at);
