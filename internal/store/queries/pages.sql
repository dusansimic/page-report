-- name: CreatePage :exec
INSERT INTO pages (id, title, content, content_type, size_bytes, created_at, created_by,
                   owner_subject, session_source, session_id, session_title)
VALUES (@id, @title, @content, @content_type, @size_bytes, @created_at, @created_by,
        @owner_subject, @session_source, @session_id, @session_title);

-- name: GetPage :one
SELECT id, title, content, content_type, size_bytes, created_at, created_by,
       owner_subject, session_source, session_id, session_title
FROM pages
WHERE id = @id;

-- name: GetPageForOwner :one
SELECT id, title, content, content_type, size_bytes, created_at, created_by,
       owner_subject, session_source, session_id, session_title
FROM pages
WHERE id = @id
  AND (owner_subject = @subject
       OR (owner_subject = '' AND created_by IN (sqlc.slice('legacy_labels'))));

-- The owner predicate (with its sqlc.slice) must stay the LAST parameterised
-- clause: for SQLite sqlc numbers named params (?1, ?2, ...) but emits the
-- expanded slice as anonymous `?`, which SQLite numbers after the highest
-- explicit index so far. A numbered parameter after the slice would collide
-- with the expanded slice values.
-- name: ListPagesByOwner :many
SELECT id, title, content_type, size_bytes, created_at, created_by,
       owner_subject, session_source, session_id, session_title
FROM pages
WHERE (CAST(@filter_by_session AS BOOLEAN) = 0
       OR (session_source = @session_source AND session_id = @session_id))
  AND (owner_subject = @subject
       OR (owner_subject = '' AND created_by IN (sqlc.slice('legacy_labels'))))
ORDER BY created_at DESC, id;

-- name: DeletePageForOwner :execrows
DELETE FROM pages
WHERE id = @id
  AND (owner_subject = @subject
       OR (owner_subject = '' AND created_by IN (sqlc.slice('legacy_labels'))));

-- name: PrunePagesForOwner :execrows
DELETE FROM pages
WHERE created_at < @cutoff
  AND (owner_subject = @subject
       OR (owner_subject = '' AND created_by IN (sqlc.slice('legacy_labels'))));
