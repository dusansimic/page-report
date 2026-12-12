package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/dusan/page-report/internal/config"
)

func TestAllowlistMatch(t *testing.T) {
	allow := NewAllowlist([]string{"Me@Example.org", "octocat", " spaced@example.org "})
	cases := []struct {
		name string
		id   Identity
		want bool
	}{
		{"email exact", Identity{Email: "me@example.org"}, true},
		{"email case-insensitive", Identity{Email: "ME@EXAMPLE.ORG"}, true},
		{"login match", Identity{Login: "OctoCat"}, true},
		{"trimmed entry", Identity{Email: "spaced@example.org"}, true},
		{"email miss, login hit", Identity{Email: "other@example.org", Login: "octocat"}, true},
		{"no match", Identity{Email: "nope@example.org", Login: "nobody"}, false},
		{"empty identity", Identity{}, false},
	}
	for _, c := range cases {
		if got := allow.Match(c.id); got != c.want {
			t.Errorf("%s: Match(%+v) = %v, want %v", c.name, c.id, got, c.want)
		}
	}
}

func testConfig() *config.Config {
	return &config.Config{
		SessionSecret: "0123456789abcdef0123456789abcdef",
		SessionTTL:    time.Hour,
		Allowlist:     []string{"me@example.org"},
		Dev:           true,
	}
}

// fakeSessionStore is an in-memory SessionStore.
type fakeSessionStore struct {
	rows    map[string]SessionRecord
	touched int
}

func newFakeSessionStore() *fakeSessionStore {
	return &fakeSessionStore{rows: map[string]SessionRecord{}}
}

func (f *fakeSessionStore) CreateSession(_ context.Context, r SessionRecord) error {
	f.rows[r.ID] = r
	return nil
}

func (f *fakeSessionStore) GetSession(_ context.Context, id string) (SessionRecord, error) {
	r, ok := f.rows[id]
	if !ok {
		return SessionRecord{}, errors.New("not found")
	}
	return r, nil
}

func (f *fakeSessionStore) TouchSession(_ context.Context, id string, at time.Time) error {
	r := f.rows[id]
	r.LastSeenAt = at
	f.rows[id] = r
	f.touched++
	return nil
}

func (f *fakeSessionStore) RevokeSession(_ context.Context, id string) error {
	r, ok := f.rows[id]
	if !ok || r.RevokedAt != nil {
		return errors.New("not found")
	}
	now := time.Now()
	r.RevokedAt = &now
	f.rows[id] = r
	return nil
}

var meID = Identity{Subject: "sub-1", Email: "me@example.org", Login: "me"}

// login saves a session and returns the request carrying its cookie plus the
// cookie itself.
func login(t *testing.T, m *SessionManager) (*http.Request, *http.Cookie) {
	t.Helper()
	rec := httptest.NewRecorder()
	if err := m.Save(rec, httptest.NewRequest("GET", "/", nil), meID); err != nil {
		t.Fatal(err)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != SessionName {
		t.Fatalf("want exactly the %s cookie, got %v", SessionName, cookies)
	}
	r := httptest.NewRequest("GET", "/p/abc", nil)
	r.AddCookie(cookies[0])
	return r, cookies[0]
}

func TestSessionRoundTrip(t *testing.T) {
	st := newFakeSessionStore()
	m := NewSessionManager(testConfig(), st)

	r, c := login(t, m)
	if c.Domain != "" || !c.HttpOnly || c.Path != "/" || c.SameSite != http.SameSiteLaxMode ||
		c.MaxAge != 3600 {
		t.Errorf("cookie attributes: %+v", c)
	}
	if c.Secure {
		t.Error("dev mode cookie must not be Secure")
	}
	if len(st.rows) != 1 {
		t.Fatalf("want one session row, got %d", len(st.rows))
	}
	sid, secret, ok := parseCookie(c.Value)
	if !ok || st.rows[sid].SecretHash != HashSecret(secret) || strings.Contains(st.rows[sid].SecretHash, secret) {
		t.Fatalf("row must hold only the secret's hash: %+v", st.rows[sid])
	}

	got, ok := m.Get(r)
	if !ok || got.Identity != meID || got.ID != sid {
		t.Fatalf("Get() = %+v, %v", got, ok)
	}
	if got.AuthTime.IsZero() {
		t.Error("AuthTime must come from the row")
	}
}

func TestSessionSecureOutsideDev(t *testing.T) {
	cfg := testConfig()
	cfg.Dev = false
	_, c := login(t, NewSessionManager(cfg, newFakeSessionStore()))
	if !c.Secure {
		t.Error("cookie must be Secure outside dev mode")
	}
}

func TestSessionExpired(t *testing.T) {
	cfg := testConfig()
	cfg.SessionTTL = -time.Minute // already expired at save time
	m := NewSessionManager(cfg, newFakeSessionStore())
	r, _ := login(t, m)
	if _, ok := m.Identity(r); ok {
		t.Fatal("expired session must not authenticate")
	}
}

func TestSessionRevoked(t *testing.T) {
	st := newFakeSessionStore()
	m := NewSessionManager(testConfig(), st)
	r, c := login(t, m)
	sid, _, _ := parseCookie(c.Value)
	if err := st.RevokeSession(context.Background(), sid); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Identity(r); ok {
		t.Fatal("revoked session must not authenticate")
	}
}

func TestSessionWrongSecretAndMalformed(t *testing.T) {
	st := newFakeSessionStore()
	m := NewSessionManager(testConfig(), st)
	_, c := login(t, m)
	sid, _, _ := parseCookie(c.Value)

	for name, v := range map[string]string{
		"wrong secret": sid + ".AAAA",
		"no dot":       sid,
		"empty secret": sid + ".",
		"unknown id":   "nope.AAAA",
		"empty":        "",
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.AddCookie(&http.Cookie{Name: SessionName, Value: v})
		if _, ok := m.Identity(r); ok {
			t.Errorf("%s: authenticated", name)
		}
	}
}

func TestSessionLeftAllowlist(t *testing.T) {
	cfg := testConfig()
	st := newFakeSessionStore()
	r, _ := login(t, NewSessionManager(cfg, st))

	cfg.Allowlist = []string{"someone-else@example.org"}
	if _, ok := NewSessionManager(cfg, st).Identity(r); ok {
		t.Fatal("an identity removed from the allowlist must lose its session")
	}
}

func TestSessionTouchThrottled(t *testing.T) {
	st := newFakeSessionStore()
	m := NewSessionManager(testConfig(), st)
	r, c := login(t, m)
	sid, _, _ := parseCookie(c.Value)

	if _, ok := m.Get(r); !ok || st.touched != 0 {
		t.Fatalf("fresh session must not be touched (touched=%d)", st.touched)
	}
	row := st.rows[sid]
	row.LastSeenAt = time.Now().Add(-2 * time.Minute)
	st.rows[sid] = row
	m.Get(r)
	m.Get(r)
	if st.touched != 1 {
		t.Fatalf("want one touch for a stale last_seen, got %d", st.touched)
	}
}

func TestSessionClearRevokes(t *testing.T) {
	st := newFakeSessionStore()
	m := NewSessionManager(testConfig(), st)
	r, c := login(t, m)
	sid, _, _ := parseCookie(c.Value)

	rec := httptest.NewRecorder()
	m.Clear(rec, r)
	if st.rows[sid].RevokedAt == nil {
		t.Fatal("logout must revoke the row")
	}
	cleared := rec.Result().Cookies()
	if len(cleared) != 1 || cleared[0].MaxAge >= 0 {
		t.Fatalf("logout must expire the cookie: %v", cleared)
	}

	// A bare id (no secret) must not revoke anything.
	r2, _ := login(t, m)
	_ = r2
	bare := httptest.NewRequest("POST", "/auth/logout", nil)
	bare.AddCookie(&http.Cookie{Name: SessionName, Value: sid2(st, sid) + ".forged"})
	m.Clear(httptest.NewRecorder(), bare)
	for id, row := range st.rows {
		if id != sid && row.RevokedAt != nil {
			t.Fatal("forged logout revoked someone's session")
		}
	}
}

// sid2 returns the id of any session other than skip.
func sid2(st *fakeSessionStore, skip string) string {
	for id := range st.rows {
		if id != skip {
			return id
		}
	}
	return ""
}

func TestSessionRelogRevokesPrevious(t *testing.T) {
	st := newFakeSessionStore()
	m := NewSessionManager(testConfig(), st)
	r, c := login(t, m)
	old, _, _ := parseCookie(c.Value)

	if err := m.Save(httptest.NewRecorder(), r, meID); err != nil {
		t.Fatal(err)
	}
	if st.rows[old].RevokedAt == nil {
		t.Error("logging in again must revoke the session the browser held")
	}
}

func TestOAuthStoreUsesOwnCookieName(t *testing.T) {
	store := NewOAuthStore(testConfig())
	r := httptest.NewRequest("GET", "/auth/login", nil)
	sess, err := store.New(r, "_gothic_session")
	if err != nil {
		t.Fatal(err)
	}
	sess.Values["k"] = "v"
	rec := httptest.NewRecorder()
	if err := sess.Save(r, rec); err != nil {
		t.Fatal(err)
	}
	cs := rec.Result().Cookies()
	if len(cs) != 1 || cs[0].Name != OAuthCookieName || cs[0].MaxAge != 600 || !cs[0].HttpOnly {
		t.Fatalf("oauth cookie: %+v", cs)
	}
}

func TestSanitizeNext(t *testing.T) {
	cases := map[string]string{
		"/p/abc":             "/p/abc",
		"/":                  "/",
		"//evil.example.org": "",
		"https://evil.org":   "",
		"":                   "",
		"relative/path":      "",
		"/ok\\..\\backslash": "",
	}
	for in, want := range cases {
		if got := sanitizeNext(in); got != want {
			t.Errorf("sanitizeNext(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLogoutRedirect(t *testing.T) {
	h := Handlers(NewSessionManager(testConfig(), newFakeSessionStore()), NewAllowlist([]string{"me@example.org"}))

	post := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/auth/logout", strings.NewReader(body))
		if body != "" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}

	// Browser form post: land back on the page it came from.
	rec := post("next=/")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Errorf("form logout: got %d %q, want 303 /", rec.Code, rec.Header().Get("Location"))
	}

	// Programmatic caller: unchanged 204, no redirect.
	if rec := post(""); rec.Code != http.StatusNoContent {
		t.Errorf("bare logout: got %d, want 204", rec.Code)
	}

	// Off-origin target is dropped, not followed.
	rec = post("next=" + url.QueryEscape("//evil.example.org"))
	if rec.Code != http.StatusNoContent || rec.Header().Get("Location") != "" {
		t.Errorf("off-origin next: got %d %q, want 204 and no Location",
			rec.Code, rec.Header().Get("Location"))
	}
}

// --- CLI tokens ---

// fakeTokenStore is the persistence slice StoreValidator needs.
type fakeTokenStore struct {
	rec     TokenRecord
	present bool
	touched []time.Time
}

func (f *fakeTokenStore) GetToken(_ context.Context, id string) (TokenRecord, error) {
	if !f.present || f.rec.ID != id {
		return TokenRecord{}, errors.New("not found")
	}
	return f.rec, nil
}

func (f *fakeTokenStore) TouchToken(_ context.Context, _ string, at time.Time) error {
	f.touched = append(f.touched, at)
	return nil
}

func mintInto(t *testing.T, f *fakeTokenStore) string {
	t.Helper()
	m, err := Mint()
	if err != nil {
		t.Fatal(err)
	}
	f.rec = TokenRecord{
		ID: m.ID, Name: "laptop", Hash: m.Hash,
		OwnerSubject: "sub-1", OwnerLogin: "alice", OwnerEmail: "alice@example.org",
	}
	f.present = true
	return m.Plaintext
}

func TestMintParseRoundTrip(t *testing.T) {
	m, err := Mint()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(m.Plaintext, TokenPrefix) {
		t.Errorf("plaintext %q lacks prefix %q", m.Plaintext, TokenPrefix)
	}
	gotID, secret, err := ParseToken(m.Plaintext)
	if err != nil {
		t.Fatal(err)
	}
	if gotID != m.ID {
		t.Errorf("id round trip: got %q, want %q", gotID, m.ID)
	}
	if HashSecret(secret) != m.Hash {
		t.Error("hash of parsed secret does not match the minted hash")
	}
	// The plaintext secret must not be derivable from what gets stored.
	if strings.Contains(m.Hash, secret) {
		t.Error("stored hash contains the secret")
	}

	other, err := Mint()
	if err != nil {
		t.Fatal(err)
	}
	if other.Plaintext == m.Plaintext || other.ID == m.ID {
		t.Error("Mint must not repeat itself")
	}
}

func TestParseTokenRejectsMalformed(t *testing.T) {
	cases := map[string]string{
		"empty":         "",
		"no prefix":     "abcdefghijkl_secret",
		"wrong prefix":  "ghp_abcdefghijkl_secret",
		"no separator":  TokenPrefix + "abcdefghijklsecret",
		"empty id":      TokenPrefix + "_secret",
		"empty secret":  TokenPrefix + "abcdefghijkl_",
		"short id":      TokenPrefix + "abc_secret",
		"long id":       TokenPrefix + "abcdefghijklmnop_secret",
		"prefix only":   TokenPrefix,
		"separator max": TokenPrefix + "_",
	}
	for name, in := range cases {
		if _, _, err := ParseToken(in); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%s (%q): got %v, want ErrInvalidToken", name, in, err)
		}
	}
}

func TestStoreValidatorAcceptsGoodToken(t *testing.T) {
	f := &fakeTokenStore{}
	plaintext := mintInto(t, f)

	id, err := NewStoreValidator(f).Validate(context.Background(), plaintext)
	if err != nil {
		t.Fatal(err)
	}
	want := Identity{Subject: "sub-1", Email: "alice@example.org", Login: "alice"}
	if id != want {
		t.Fatalf("identity: got %+v, want %+v", id, want)
	}
	if len(f.touched) != 1 {
		t.Errorf("first use must record last_used_at, got %d writes", len(f.touched))
	}
}

func TestStoreValidatorRejections(t *testing.T) {
	past := time.Now().Add(-time.Hour).UTC()
	future := time.Now().Add(time.Hour).UTC()

	t.Run("wrong secret", func(t *testing.T) {
		f := &fakeTokenStore{}
		plaintext := mintInto(t, f)
		id, _, _ := ParseToken(plaintext)
		forged := TokenPrefix + id + "_" + "not-the-secret"
		if _, err := NewStoreValidator(f).Validate(context.Background(), forged); err == nil {
			t.Fatal("a forged secret must be rejected")
		}
	})

	t.Run("unknown id", func(t *testing.T) {
		f := &fakeTokenStore{}
		mintInto(t, f)
		other, _ := Mint()
		if _, err := NewStoreValidator(f).Validate(context.Background(), other.Plaintext); err == nil {
			t.Fatal("an unknown id must be rejected")
		}
	})

	t.Run("revoked", func(t *testing.T) {
		f := &fakeTokenStore{}
		plaintext := mintInto(t, f)
		f.rec.RevokedAt = &past
		if _, err := NewStoreValidator(f).Validate(context.Background(), plaintext); err == nil {
			t.Fatal("a revoked token must be rejected")
		}
	})

	t.Run("expired", func(t *testing.T) {
		f := &fakeTokenStore{}
		plaintext := mintInto(t, f)
		f.rec.ExpiresAt = &past
		if _, err := NewStoreValidator(f).Validate(context.Background(), plaintext); err == nil {
			t.Fatal("an expired token must be rejected")
		}
	})

	t.Run("not yet expired", func(t *testing.T) {
		f := &fakeTokenStore{}
		plaintext := mintInto(t, f)
		f.rec.ExpiresAt = &future
		if _, err := NewStoreValidator(f).Validate(context.Background(), plaintext); err != nil {
			t.Fatalf("a live token must be accepted: %v", err)
		}
	})
}

// last_used_at is display-only bookkeeping; it must not cost a write on every
// authenticated request against a single-connection database.
func TestStoreValidatorThrottlesTouch(t *testing.T) {
	f := &fakeTokenStore{}
	plaintext := mintInto(t, f)
	recent := time.Now().UTC()
	f.rec.LastUsedAt = &recent

	v := NewStoreValidator(f)
	if _, err := v.Validate(context.Background(), plaintext); err != nil {
		t.Fatal(err)
	}
	if len(f.touched) != 0 {
		t.Errorf("recent use must not be rewritten, got %d writes", len(f.touched))
	}

	stale := time.Now().Add(-2 * touchInterval).UTC()
	f.rec.LastUsedAt = &stale
	if _, err := v.Validate(context.Background(), plaintext); err != nil {
		t.Fatal(err)
	}
	if len(f.touched) != 1 {
		t.Errorf("stale use must be refreshed, got %d writes", len(f.touched))
	}
}
