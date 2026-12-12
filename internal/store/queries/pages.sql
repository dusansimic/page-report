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
       OR (owner_subject = '' AND created_by = ANY(@legacy_labels::text[])));

-- name: ListPagesByOwner :many
SELECT id, title, content_type, size_bytes, created_at, created_by,
       owner_subject, session_source, session_id, session_title
FROM pages
WHERE (owner_subject = @subject
       OR (owner_subject = '' AND created_by = ANY(@legacy_labels::text[])))
  AND (@filter_by_session::boolean = false
       OR (session_source = @session_source::text AND session_id = @session_id::text))
ORDER BY created_at DESC, id;

-- name: DeletePageForOwner :execrows
DELETE FROM pages
WHERE id = @id
  AND (owner_subject = @subject
       OR (owner_subject = '' AND created_by = ANY(@legacy_labels::text[])));

-- name: PrunePagesForOwner :execrows
DELETE FROM pages
WHERE created_at < @cutoff
  AND (owner_subject = @subject
       OR (owner_subject = '' AND created_by = ANY(@legacy_labels::text[])));
