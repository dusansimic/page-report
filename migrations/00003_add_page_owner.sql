-- +goose Up
ALTER TABLE pages ADD COLUMN owner_subject TEXT NOT NULL DEFAULT '';

CREATE INDEX idx_pages_owner ON pages(owner_subject, created_at DESC);

-- +goose Down
DROP INDEX idx_pages_owner;
ALTER TABLE pages DROP COLUMN owner_subject;
