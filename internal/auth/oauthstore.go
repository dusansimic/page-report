package auth

import (
	"net/http"

	"github.com/gorilla/sessions"

	"github.com/dusan/page-report/internal/config"
)

// OAuthCookieName is the cookie goth uses for the OAuth state round trip. It
// is distinct from pr_session: it carries no identity, only the in-flight
// authorization state, and lives for ten minutes.
const OAuthCookieName = "pr_oauth"

// oauthStore is a signed cookie store that always uses OAuthCookieName.
// gothic.SessionName is a constant, so the name gothic asks for is ignored and
// replaced here.
type oauthStore struct {
	*sessions.CookieStore
}

func (s oauthStore) Get(r *http.Request, _ string) (*sessions.Session, error) {
	return s.CookieStore.Get(r, OAuthCookieName)
}

func (s oauthStore) New(r *http.Request, _ string) (*sessions.Session, error) {
	return s.CookieStore.New(r, OAuthCookieName)
}

// NewOAuthStore returns the store handed to gothic. It is the only user of
// session_secret now that web sessions live in the database.
func NewOAuthStore(cfg *config.Config) sessions.Store {
	cs := sessions.NewCookieStore([]byte(cfg.SessionSecret))
	cs.Options = &sessions.Options{
		Path:     "/",
		MaxAge:   600,
		HttpOnly: true,
		Secure:   !cfg.Dev,
		SameSite: http.SameSiteLaxMode,
	}
	return oauthStore{cs}
}
