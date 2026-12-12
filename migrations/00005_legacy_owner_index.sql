-- +goose Up
-- Legacy rows (owner_subject = '') are matched on created_by; this partial
-- index serves that branch of the owner predicate.
CREATE INDEX idx_pages_legacy_created_by ON pages (created_by, created_at DESC) WHERE owner_subject = '';

-- +goose Down
DROP INDEX idx_pages_legacy_created_by;
