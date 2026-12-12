-- +goose Up
CREATE TABLE web_sessions (
    id           TEXT PRIMARY KEY,
    secret_hash  TEXT NOT NULL,
    subject      TEXT NOT NULL,
    email        TEXT NOT NULL DEFAULT '',
    login        TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    auth_time    INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL,
    user_agent   TEXT NOT NULL DEFAULT '',
    revoked_at   INTEGER
);

CREATE INDEX idx_web_sessions_subject ON web_sessions (subject, created_at DESC);
CREATE INDEX idx_web_sessions_expires ON web_sessions (expires_at);

-- +goose Down
DROP TABLE web_sessions;
