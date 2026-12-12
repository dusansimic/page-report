-- name: CreateSession :exec
INSERT INTO web_sessions (id, secret_hash, subject, email, login, created_at,
                          auth_time, last_seen_at, expires_at, user_agent)
VALUES (@id, @secret_hash, @subject, @email, @login, @created_at,
        @auth_time, @last_seen_at, @expires_at, @user_agent);

-- name: GetSession :one
SELECT id, secret_hash, subject, email, login, created_at, auth_time,
       last_seen_at, expires_at, user_agent, revoked_at
FROM web_sessions
WHERE id = @id;

-- name: TouchSession :exec
UPDATE web_sessions SET last_seen_at = @last_seen_at WHERE id = @id;

-- name: ListActiveSessionsBySubject :many
SELECT id, secret_hash, subject, email, login, created_at, auth_time,
       last_seen_at, expires_at, user_agent, revoked_at
FROM web_sessions
WHERE subject = @subject AND revoked_at IS NULL AND expires_at > @now
ORDER BY created_at DESC, id;

-- name: ListActiveSessions :many
SELECT id, secret_hash, subject, email, login, created_at, auth_time,
       last_seen_at, expires_at, user_agent, revoked_at
FROM web_sessions
WHERE revoked_at IS NULL AND expires_at > @now
ORDER BY created_at DESC, id;

-- name: RevokeSession :execrows
UPDATE web_sessions
SET revoked_at = @revoked_at
WHERE id = @id AND revoked_at IS NULL;

-- name: RevokeSessionForSubject :execrows
UPDATE web_sessions
SET revoked_at = @revoked_at
WHERE id = @id AND subject = @subject AND revoked_at IS NULL;

-- name: RevokeSessionsForSubject :execrows
UPDATE web_sessions
SET revoked_at = @revoked_at
WHERE subject = @subject AND revoked_at IS NULL;

-- name: DeleteExpiredSessions :execrows
DELETE FROM web_sessions WHERE expires_at < @before;
