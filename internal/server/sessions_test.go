package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	pagereportv1 "github.com/dusan/page-report/gen/pagereport/v1"
	"github.com/dusan/page-report/internal/auth"
	"github.com/dusan/page-report/internal/config"
	"github.com/dusan/page-report/internal/store"
)

// authSessions adapts store.Store to auth.SessionStore, like cmd/pr-server.
type authSessions struct{ st store.Store }

func (a authSessions) CreateSession(ctx context.Context, r auth.SessionRecord) error {
	return a.st.CreateSession(ctx, store.WebSession{
		ID: r.ID, SecretHash: r.SecretHash, Subject: r.Subject, Email: r.Email,
		Login: r.Login, CreatedAt: r.CreatedAt, AuthTime: r.AuthTime,
		LastSeenAt: r.LastSeenAt, ExpiresAt: r.ExpiresAt, UserAgent: r.UserAgent,
	})
}

func (a authSessions) GetSession(ctx context.Context, id string) (auth.SessionRecord, error) {
	w, err := a.st.GetSession(ctx, id)
	if err != nil {
		return auth.SessionRecord{}, err
	}
	return auth.SessionRecord{
		ID: w.ID, SecretHash: w.SecretHash, Subject: w.Subject, Email: w.Email,
		Login: w.Login, CreatedAt: w.CreatedAt, AuthTime: w.AuthTime,
		LastSeenAt: w.LastSeenAt, ExpiresAt: w.ExpiresAt, UserAgent: w.UserAgent,
		RevokedAt: w.RevokedAt,
	}, nil
}

func (a authSessions) TouchSession(ctx context.Context, id string, at time.Time) error {
	return a.st.TouchSession(ctx, id, at)
}

func (a authSessions) RevokeSession(ctx context.Context, id string) error {
	return a.st.RevokeSession(ctx, id)
}

type sessionEnv struct {
	st      store.Store
	cfg     *config.Config
	mgr     *auth.SessionManager
	handler http.Handler
	ts      *httptest.Server
}

// newSessionEnv runs the dashboard against a real store and the real session
// manager. alice is an admin; bob and carol are plain users.
func newSessionEnv(t *testing.T) *sessionEnv {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Config{
		BaseURL:               baseURL,
		SessionTTL:            time.Hour,
		TokenMintReauthWindow: 10 * time.Minute,
		Allowlist:             []string{"alice@example.org", "bob@example.org", "carol@example.org"},
		Admins:                []string{"alice@example.org", "mallory@example.org"},
	}
	mgr := auth.NewSessionManager(cfg, authSessions{st})
	allow := auth.NewAllowlist(cfg.Allowlist)
	srv := New(cfg, st, fakeValidator{}, allow, mgr, auth.Handlers(mgr, allow))
	h := srv.Handler()
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return &sessionEnv{st: st, cfg: cfg, mgr: mgr, handler: h, ts: ts}
}

// login performs what the OAuth callback does and returns the cookie header
// value and the new session id.
func (e *sessionEnv) login(t *testing.T, mgr *auth.SessionManager, name string) (cookie, sid string) {
	t.Helper()
	if mgr == nil {
		mgr = e.mgr
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/auth/callback", nil)
	req.Header.Set("User-Agent", "TestBrowser/1.0")
	err := mgr.Save(rec, req, auth.Identity{Subject: "sub-" + name, Email: name + "@example.org"})
	if err != nil {
		t.Fatal(err)
	}
	c := rec.Result().Cookies()[0]
	sid, _, _ = strings.Cut(c.Value, ".")
	return c.Name + "=" + c.Value, sid
}

func (e *sessionEnv) dash(cookie string) dashAPI {
	return dashAPI{c: dashClient(e.ts, map[string]string{"Cookie": cookie})}
}

type dashAPI struct {
	c interface {
		GetSession(context.Context, *connect.Request[pagereportv1.GetSessionRequest]) (*connect.Response[pagereportv1.GetSessionResponse], error)
		ListSessions(context.Context, *connect.Request[pagereportv1.DashboardServiceListSessionsRequest]) (*connect.Response[pagereportv1.DashboardServiceListSessionsResponse], error)
		RevokeSession(context.Context, *connect.Request[pagereportv1.DashboardServiceRevokeSessionRequest]) (*connect.Response[pagereportv1.DashboardServiceRevokeSessionResponse], error)
		RevokeAllSessions(context.Context, *connect.Request[pagereportv1.DashboardServiceRevokeAllSessionsRequest]) (*connect.Response[pagereportv1.DashboardServiceRevokeAllSessionsResponse], error)
		CreateToken(context.Context, *connect.Request[pagereportv1.CreateTokenRequest]) (*connect.Response[pagereportv1.CreateTokenResponse], error)
	}
}

func (d dashAPI) list(t *testing.T, all bool) []*pagereportv1.WebSessionMeta {
	t.Helper()
	resp, err := d.c.ListSessions(context.Background(), connect.NewRequest(
		&pagereportv1.DashboardServiceListSessionsRequest{All: all}))
	if err != nil {
		t.Fatal(err)
	}
	return resp.Msg.GetSessions()
}

func (d dashAPI) revoke(id string) error {
	_, err := d.c.RevokeSession(context.Background(), connect.NewRequest(
		&pagereportv1.DashboardServiceRevokeSessionRequest{Id: id}))
	return err
}

func (d dashAPI) authenticated(t *testing.T) bool {
	t.Helper()
	resp, err := d.c.GetSession(context.Background(),
		connect.NewRequest(&pagereportv1.GetSessionRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	return resp.Msg.GetAuthenticated()
}

func TestLoginCreatesSessionRow(t *testing.T) {
	e := newSessionEnv(t)
	cookie, sid := e.login(t, nil, "bob")

	row, err := e.st.GetSession(context.Background(), sid)
	if err != nil {
		t.Fatalf("login must create a row: %v", err)
	}
	if row.Subject != "sub-bob" || row.UserAgent != "TestBrowser/1.0" || row.RevokedAt != nil ||
		!row.ExpiresAt.After(time.Now()) {
		t.Fatalf("row: %+v", row)
	}
	if strings.Contains(cookie, row.SecretHash) {
		t.Error("cookie must not carry the stored hash")
	}
	if !e.dash(cookie).authenticated(t) {
		t.Error("fresh cookie must authenticate")
	}
}

func TestRevokedSessionIsUnauthenticated(t *testing.T) {
	e := newSessionEnv(t)
	cookie, sid := e.login(t, nil, "bob")
	d := e.dash(cookie)
	if !d.authenticated(t) {
		t.Fatal("precondition: authenticated")
	}
	if err := e.st.RevokeSession(context.Background(), sid); err != nil {
		t.Fatal(err)
	}
	if d.authenticated(t) {
		t.Error("revoked session must read as logged out on the next request")
	}
	// Reports are gated by the same cookie.
	rec := doReqHeaders(e.handler, "GET", "/p/whatever", map[string]string{"Cookie": cookie})
	if rec.Code == http.StatusOK {
		t.Errorf("revoked session opened a page: %d", rec.Code)
	}
}

func TestExpiredSessionIsUnauthenticated(t *testing.T) {
	e := newSessionEnv(t)
	short := *e.cfg
	short.SessionTTL = -time.Minute
	cookie, _ := e.login(t, auth.NewSessionManager(&short, authSessions{e.st}), "bob")
	if e.dash(cookie).authenticated(t) {
		t.Error("expired session must read as logged out")
	}
}

func TestLogoutRevokesRow(t *testing.T) {
	e := newSessionEnv(t)
	cookie, sid := e.login(t, nil, "bob")

	r := httptest.NewRequest("POST", "/auth/logout", nil)
	r.Header.Set("Cookie", cookie)
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, r)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("logout: %d", rec.Code)
	}
	row, err := e.st.GetSession(context.Background(), sid)
	if err != nil || row.RevokedAt == nil {
		t.Fatalf("logout must set revoked_at: %+v, %v", row, err)
	}
	if e.dash(cookie).authenticated(t) {
		t.Error("cookie must be dead after logout")
	}
}

func TestSessionsListScopedToCaller(t *testing.T) {
	e := newSessionEnv(t)
	bobCookie, bobID := e.login(t, nil, "bob")
	_, bobID2 := e.login(t, nil, "bob")
	_, carolID := e.login(t, nil, "carol")

	got := e.dash(bobCookie).list(t, false)
	if len(got) != 2 {
		t.Fatalf("bob sees %d sessions, want his 2", len(got))
	}
	var current int
	for _, s := range got {
		if s.GetSubject() != "sub-bob" || s.GetId() == carolID {
			t.Errorf("foreign session leaked: %+v", s)
		}
		if s.GetCurrent() {
			current++
			if s.GetId() != bobID {
				t.Errorf("current flag on %s, want %s", s.GetId(), bobID)
			}
		}
		if s.GetUserAgent() != "TestBrowser/1.0" {
			t.Errorf("user agent = %q", s.GetUserAgent())
		}
	}
	if current != 1 {
		t.Errorf("want exactly one current session, got %d (other id %s)", current, bobID2)
	}

	// A non-admin asking for all still gets only their own.
	if all := e.dash(bobCookie).list(t, true); len(all) != 2 {
		t.Errorf("non-admin all=true returned %d sessions, want own 2", len(all))
	}
}

func TestNonAdminCannotRevokeOthers(t *testing.T) {
	e := newSessionEnv(t)
	bobCookie, _ := e.login(t, nil, "bob")
	_, carolID := e.login(t, nil, "carol")
	d := e.dash(bobCookie)

	if err := d.revoke(carolID); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("revoke other's session: got %v, want not_found", err)
	}
	if err := d.revoke("does-not-exist"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("revoke unknown id: got %v, want not_found (same as above)", err)
	}
	if row, _ := e.st.GetSession(context.Background(), carolID); row.RevokedAt != nil {
		t.Fatal("carol's session was revoked by bob")
	}

	_, err := d.c.RevokeAllSessions(context.Background(), connect.NewRequest(
		&pagereportv1.DashboardServiceRevokeAllSessionsRequest{Subject: "sub-carol"}))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("revoke-all for other subject: got %v, want not_found", err)
	}
	if got, _ := d.c.GetSession(context.Background(), connect.NewRequest(
		&pagereportv1.GetSessionRequest{})); got.Msg.GetIsAdmin() {
		t.Error("bob must not read as admin")
	}
}

func TestAdminListsAndRevokesAll(t *testing.T) {
	e := newSessionEnv(t)
	aliceCookie, _ := e.login(t, nil, "alice")
	_, bobID := e.login(t, nil, "bob")
	_, carolID := e.login(t, nil, "carol")
	d := e.dash(aliceCookie)

	if resp, err := d.c.GetSession(context.Background(),
		connect.NewRequest(&pagereportv1.GetSessionRequest{})); err != nil || !resp.Msg.GetIsAdmin() {
		t.Fatalf("alice must read as admin: %v", err)
	}
	if own := d.list(t, false); len(own) != 1 {
		t.Errorf("admin all=false returned %d, want own 1", len(own))
	}
	if all := d.list(t, true); len(all) != 3 {
		t.Fatalf("admin all=true returned %d sessions, want 3", len(all))
	}

	if err := d.revoke(bobID); err != nil {
		t.Fatalf("admin revoke: %v", err)
	}
	resp, err := d.c.RevokeAllSessions(context.Background(), connect.NewRequest(
		&pagereportv1.DashboardServiceRevokeAllSessionsRequest{Subject: "sub-carol"}))
	if err != nil || resp.Msg.GetRevoked() != 1 {
		t.Fatalf("admin revoke-all: %v, %v", resp, err)
	}
	for _, id := range []string{bobID, carolID} {
		if row, _ := e.st.GetSession(context.Background(), id); row.RevokedAt == nil {
			t.Errorf("session %s not revoked", id)
		}
	}
	if all := d.list(t, true); len(all) != 1 {
		t.Errorf("revoked sessions must drop out of the list, got %d", len(all))
	}
}

// An entry in admins that is not on the allowlist grants nothing.
func TestAdminMustBeAllowlisted(t *testing.T) {
	e := newSessionEnv(t)
	s := New(e.cfg, e.st, fakeValidator{}, auth.NewAllowlist(e.cfg.Allowlist), e.mgr, nil)
	if s.isAdmin(auth.Identity{Subject: "m", Email: "mallory@example.org"}) {
		t.Error("admin off the allowlist must not be admin")
	}
	if !s.isAdmin(auth.Identity{Subject: "a", Email: "alice@example.org"}) {
		t.Error("allowlisted admin must be admin")
	}
}

func TestUserRevokesOwnSessionAndAll(t *testing.T) {
	e := newSessionEnv(t)
	cookie, sid := e.login(t, nil, "bob")
	_, other := e.login(t, nil, "bob")
	d := e.dash(cookie)

	if err := d.revoke(other); err != nil {
		t.Fatalf("own session revoke: %v", err)
	}
	if row, _ := e.st.GetSession(context.Background(), other); row.RevokedAt == nil {
		t.Error("own other session not revoked")
	}

	resp, err := d.c.RevokeAllSessions(context.Background(), connect.NewRequest(
		&pagereportv1.DashboardServiceRevokeAllSessionsRequest{Subject: "sub-bob"}))
	if err != nil || resp.Msg.GetRevoked() != 1 {
		t.Fatalf("log out everywhere: %v, %v", resp, err)
	}
	if row, _ := e.st.GetSession(context.Background(), sid); row.RevokedAt == nil {
		t.Error("current session must be included in log-out-everywhere")
	}
	if d.authenticated(t) {
		t.Error("own session must be dead after revoke-all")
	}
}

// The fresh-auth gate reads auth_time from the row, not from the cookie or
// from last-seen activity.
func TestReauthRequiredFromRowAuthTime(t *testing.T) {
	e := newSessionEnv(t)
	ctx := context.Background()

	cookie, _ := e.login(t, nil, "bob")
	if _, err := e.dash(cookie).c.CreateToken(ctx, connect.NewRequest(
		&pagereportv1.CreateTokenRequest{Name: "x"})); err != nil {
		t.Fatalf("fresh session mint: %v", err)
	}

	// A live session whose authentication is an hour old but which was seen
	// just now: only auth_time may decide.
	now := time.Now().UTC()
	err := e.st.CreateSession(ctx, store.WebSession{
		ID: "stale1", SecretHash: auth.HashSecret("sekrit"), Subject: "sub-bob",
		Email: "bob@example.org", CreatedAt: now.Add(-time.Hour),
		AuthTime: now.Add(-time.Hour), LastSeenAt: now, ExpiresAt: now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	d := e.dash("pr_session=stale1.sekrit")
	if !d.authenticated(t) {
		t.Fatal("stale-auth session must still be a valid session")
	}
	_, err = d.c.CreateToken(ctx, connect.NewRequest(&pagereportv1.CreateTokenRequest{Name: "y"}))
	if connect.CodeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), reauthRequired) {
		t.Fatalf("stale auth_time: got %v, want permission_denied %q", err, reauthRequired)
	}
}
