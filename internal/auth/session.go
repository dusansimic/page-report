package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/dusan/page-report/internal/config"
	"github.com/dusan/page-report/internal/id"
)

// SessionName is the cookie name for the human web session.
const SessionName = "pr_session"

const (
	// sessionTouchInterval bounds how often last_seen_at is written: a page load
	// fans out into several RPCs, and none of them needs a write.
	sessionTouchInterval = time.Minute
	// maxUserAgentLen keeps a hostile header from bloating the table.
	maxUserAgentLen = 512
)

// Session is a validated web session.
type Session struct {
	// ID is the public session id, safe to show and to pass to revoke calls.
	ID       string
	Identity Identity
	// AuthTime is when the user last completed the OAuth flow. It is set at
	// login and never refreshed by ordinary requests, so it measures the age
	// of the authentication rather than of the cookie. Minting a CLI token
	// checks it: see config.TokenMintReauthWindow.
	AuthTime time.Time
}

// SessionRecord is a session row as the manager sees it.
type SessionRecord struct {
	ID         string
	SecretHash string
	Subject    string
	Email      string
	Login      string
	CreatedAt  time.Time
	AuthTime   time.Time
	LastSeenAt time.Time
	ExpiresAt  time.Time
	UserAgent  string
	RevokedAt  *time.Time
}

// SessionStore is the persistence slice the manager needs. The adapter lives
// in cmd/pr-server so this package stays free of the persistence layer.
// GetSession must return an error for an unknown id.
type SessionStore interface {
	CreateSession(ctx context.Context, rec SessionRecord) error
	GetSession(ctx context.Context, id string) (SessionRecord, error)
	TouchSession(ctx context.Context, id string, at time.Time) error
	RevokeSession(ctx context.Context, id string) error
}

// SessionManager manages the database-backed session cookie.
//
// The cookie value is "<id>.<secret>": id is the row's primary key, secret is
// 256 random bits of which only the SHA-256 is stored. There is no signed or
// self-describing state in the cookie, so revoking a row ends the session on
// the very next request.
type SessionManager struct {
	store  SessionStore
	allow  *Allowlist
	ttl    time.Duration
	secure bool
	now    func() time.Time
}

// NewSessionManager builds a manager from the config.
//
// The cookie is host-only (no Domain attribute), HttpOnly, and Secure unless
// running in dev mode. SameSite is Lax, deliberately, not Strict: report links
// get opened from chat clients and other external contexts, and under Strict
// the cookie would be withheld on that first top-level navigation, showing a
// logged-out page until the user reloaded. Lax still withholds the cookie from
// cross-site POST, which is what every Connect RPC is, so CSRF protection is
// not weakened by the choice.
func NewSessionManager(cfg *config.Config, st SessionStore) *SessionManager {
	return &SessionManager{
		store:  st,
		allow:  NewAllowlist(cfg.Allowlist),
		ttl:    cfg.SessionTTL,
		secure: !cfg.Dev,
		now:    time.Now,
	}
}

// Secure reports whether cookies are marked Secure.
func (m *SessionManager) Secure() bool { return m.secure }

// parseCookie splits "<id>.<secret>". Ids are base62 and secrets base64url,
// so neither contains a dot.
func parseCookie(v string) (sessionID, secret string, ok bool) {
	sessionID, secret, ok = strings.Cut(v, ".")
	return sessionID, secret, ok && sessionID != "" && secret != ""
}

// lookup finds and verifies the row behind the request's cookie. It does not
// check revocation or expiry.
func (m *SessionManager) lookup(r *http.Request) (SessionRecord, bool) {
	c, err := r.Cookie(SessionName)
	if err != nil {
		return SessionRecord{}, false
	}
	sessionID, secret, ok := parseCookie(c.Value)
	if !ok {
		return SessionRecord{}, false
	}
	rec, err := m.store.GetSession(r.Context(), sessionID)
	if err != nil {
		return SessionRecord{}, false
	}
	if subtle.ConstantTimeCompare([]byte(HashSecret(secret)), []byte(rec.SecretHash)) != 1 {
		return SessionRecord{}, false
	}
	return rec, true
}

// Get validates the session cookie. It returns false for a missing, malformed,
// unknown, revoked or expired session, and for an identity that has since left
// the allowlist.
func (m *SessionManager) Get(r *http.Request) (Session, bool) {
	rec, ok := m.lookup(r)
	if !ok {
		return Session{}, false
	}
	now := m.now()
	if rec.RevokedAt != nil || !now.Before(rec.ExpiresAt) {
		return Session{}, false
	}
	identity := Identity{Subject: rec.Subject, Email: rec.Email, Login: rec.Login}
	if rec.Subject == "" || !m.allow.Match(identity) {
		return Session{}, false
	}
	if now.Sub(rec.LastSeenAt) > sessionTouchInterval {
		// Best effort: failing to record activity must not log the user out.
		_ = m.store.TouchSession(r.Context(), rec.ID, now.UTC())
	}
	return Session{ID: rec.ID, Identity: identity, AuthTime: rec.AuthTime.UTC()}, true
}

// Identity returns just the identity from the session cookie. This satisfies
// the server package's SessionReader interface.
func (m *SessionManager) Identity(r *http.Request) (Identity, bool) {
	sess, ok := m.Get(r)
	return sess.Identity, ok
}

// Save creates a session row for the identity and sets the cookie, stamping
// the authentication time. Only the login callback calls this, so auth_time
// tracks real authentications and is not refreshed by traffic. A session the
// browser already held is revoked: logging in again replaces it.
func (m *SessionManager) Save(w http.ResponseWriter, r *http.Request, ident Identity) error {
	if old, ok := m.lookup(r); ok {
		_ = m.store.RevokeSession(r.Context(), old.ID)
	}

	sessionID, err := id.New()
	if err != nil {
		return fmt.Errorf("session id: %w", err)
	}
	buf := make([]byte, secretBytes)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Errorf("session secret: %w", err)
	}
	secret := base64.RawURLEncoding.EncodeToString(buf)

	now := m.now().UTC()
	rec := SessionRecord{
		ID: sessionID, SecretHash: HashSecret(secret),
		Subject: ident.Subject, Email: ident.Email, Login: ident.Login,
		CreatedAt: now, AuthTime: now, LastSeenAt: now, ExpiresAt: now.Add(m.ttl),
		UserAgent: truncate(r.UserAgent(), maxUserAgentLen),
	}
	if err := m.store.CreateSession(r.Context(), rec); err != nil {
		return fmt.Errorf("save session: %w", err)
	}
	http.SetCookie(w, m.cookie(sessionID+"."+secret, int(m.ttl.Seconds())))
	return nil
}

// Clear revokes the session behind the cookie, if it is genuine, and expires
// the cookie. The secret is verified first so a bare id cannot be used to
// revoke somebody else's session.
func (m *SessionManager) Clear(w http.ResponseWriter, r *http.Request) {
	if rec, ok := m.lookup(r); ok {
		// Already revoked or gone is fine; the cookie is cleared regardless.
		_ = m.store.RevokeSession(r.Context(), rec.ID)
	}
	http.SetCookie(w, m.cookie("", -1))
}

func (m *SessionManager) cookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     SessionName,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   m.secure,
		SameSite: http.SameSiteLaxMode,
	}
}

func truncate(s string, n int) string {
	s = strings.ToValidUTF8(s, "")
	if len(s) > n {
		s = strings.ToValidUTF8(s[:n], "")
	}
	return s
}
