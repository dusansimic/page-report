-- +goose Up
CREATE TABLE pages (
    id             TEXT PRIMARY KEY,
    title          TEXT NOT NULL DEFAULT '',
    content        BYTEA NOT NULL,
    content_type   TEXT NOT NULL DEFAULT 'text/html; charset=utf-8',
    size_bytes     BIGINT NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL,
    created_by     TEXT NOT NULL,
    owner_subject  TEXT NOT NULL DEFAULT '',
    session_source TEXT NOT NULL DEFAULT '',
    session_id     TEXT NOT NULL DEFAULT '',
    session_title  TEXT NOT NULL DEFAULT ''
);

CREATE INDEX idx_pages_created_at ON pages (created_at);
CREATE INDEX idx_pages_owner ON pages (owner_subject, created_at DESC);
CREATE INDEX idx_pages_owner_session
    ON pages (owner_subject, session_source, session_id, created_at DESC);
-- Legacy rows (owner_subject = '') are matched on created_by; this partial
-- index lets the planner BitmapOr that branch with the owner_subject branch.
CREATE INDEX idx_pages_legacy_created_by
    ON pages (created_by, created_at DESC) WHERE owner_subject = '';

CREATE TABLE api_tokens (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL DEFAULT '',
    token_hash    TEXT NOT NULL,
    owner_subject TEXT NOT NULL,
    owner_login   TEXT NOT NULL DEFAULT '',
    owner_email   TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL,
    last_used_at  TIMESTAMPTZ,
    expires_at    TIMESTAMPTZ,
    revoked_at    TIMESTAMPTZ
);

CREATE INDEX idx_api_tokens_owner ON api_tokens (owner_subject, created_at DESC);

-- +goose Down
DROP TABLE api_tokens;
DROP TABLE pages;
