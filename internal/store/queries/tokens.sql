-- name: CreateToken :exec
INSERT INTO api_tokens (id, name, token_hash, owner_subject, owner_login, owner_email,
                        created_at, expires_at)
VALUES (@id, @name, @token_hash, @owner_subject, @owner_login, @owner_email,
        @created_at, @expires_at);

-- name: GetToken :one
SELECT id, name, token_hash, owner_subject, owner_login, owner_email,
       created_at, last_used_at, expires_at, revoked_at
FROM api_tokens
WHERE id = @id;

-- name: ListTokensByOwner :many
SELECT id, name, token_hash, owner_subject, owner_login, owner_email,
       created_at, last_used_at, expires_at, revoked_at
FROM api_tokens
WHERE owner_subject = @subject
ORDER BY created_at DESC, id;

-- Clearing revoked_at and last_used_at makes a rotated token read as the
-- fresh credential it is, rather than inheriting the old one's history.
-- name: UpdateTokenHash :execrows
UPDATE api_tokens
SET token_hash = @token_hash, revoked_at = NULL, last_used_at = NULL
WHERE id = @id AND owner_subject = @subject;

-- name: RevokeToken :execrows
UPDATE api_tokens
SET revoked_at = @revoked_at
WHERE id = @id AND owner_subject = @subject AND revoked_at IS NULL;

-- name: DeleteToken :execrows
DELETE FROM api_tokens
WHERE id = @id AND owner_subject = @subject;

-- name: TouchToken :exec
UPDATE api_tokens SET last_used_at = @last_used_at WHERE id = @id;
