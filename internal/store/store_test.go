package store_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/dusan/page-report/internal/store"
)

// testStore opens a fresh, migrated SQLite database in a temp dir.
func testStore(t *testing.T) store.Store {
	t.Helper()
	s, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

var alice = store.Owner{Subject: "sub-alice", Email: "alice@example.org", Login: "alice"}
var bob = store.Owner{Subject: "sub-bob", Email: "bob@example.org", Login: "bob"}

func TestStoreLifecycle(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()

	p := store.Page{
		ID: "abc123", Title: "t", Content: []byte("<html></html>"),
		ContentType: "text/html; charset=utf-8", SizeBytes: 13,
		CreatedAt: time.Now().UTC().Truncate(time.Second), CreatedBy: alice.Email,
		OwnerSubject: alice.Subject,
	}
	if err := s.CreatePage(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := s.CreatePage(ctx, p); !store.IsDuplicateID(err) {
		t.Fatalf("duplicate insert: got %v, want duplicate-id error", err)
	}

	got, err := s.GetPage(ctx, "abc123")
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Content) != "<html></html>" || got.CreatedBy != p.CreatedBy ||
		!got.CreatedAt.Equal(p.CreatedAt) || got.OwnerSubject != alice.Subject {
		t.Fatalf("get mismatch: %+v", got)
	}
	if _, err := s.GetPage(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing page: got %v", err)
	}

	list, err := s.ListPagesByOwner(ctx, alice, store.PageFilter{})
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v, %d entries", err, len(list))
	}
	if list[0].Content != nil {
		t.Fatal("list must not include content")
	}

	n, err := s.PrunePagesForOwner(ctx, time.Now().Add(time.Hour), alice)
	if err != nil || n != 1 {
		t.Fatalf("prune: %v, deleted %d", err, n)
	}
	if err := s.DeletePageForOwner(ctx, "abc123", alice); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("delete after prune: got %v, want store.ErrNotFound", err)
	}
}

// Ownership is the whole point of the dashboard: one user must never see or
// mutate another's pages through any owner-scoped path.
func TestPageOwnerIsolation(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	mk := func(id string, o store.Owner) {
		if err := s.CreatePage(ctx, store.Page{
			ID: id, Content: []byte("x"), ContentType: "text/html; charset=utf-8", SizeBytes: 1,
			CreatedAt: now, CreatedBy: o.Email, OwnerSubject: o.Subject,
		}); err != nil {
			t.Fatal(err)
		}
	}
	mk("alice-1", alice)
	mk("bob-1", bob)

	list, err := s.ListPagesByOwner(ctx, alice, store.PageFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != "alice-1" {
		t.Fatalf("alice sees %+v, want only alice-1", list)
	}

	if _, err := s.GetPageForOwner(ctx, "bob-1", alice); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("cross-owner get: got %v, want store.ErrNotFound", err)
	}
	if err := s.DeletePageForOwner(ctx, "bob-1", alice); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("cross-owner delete: got %v, want store.ErrNotFound", err)
	}
	n, err := s.PrunePagesForOwner(ctx, now.Add(time.Hour), alice)
	if err != nil || n != 1 {
		t.Fatalf("prune scoped to alice: %v, deleted %d, want 1", err, n)
	}
	if _, err := s.GetPage(ctx, "bob-1"); err != nil {
		t.Errorf("bob's page must survive alice's prune: %v", err)
	}
}

// Pages written before the owner_subject migration have no owner_subject, only a
// created_by label. They must remain reachable by the user that label names.
func TestLegacyPagesMatchOnCreatedBy(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	legacy := store.Page{
		ID: "legacy-1", Content: []byte("x"), ContentType: "text/html; charset=utf-8", SizeBytes: 1,
		CreatedAt: now, CreatedBy: alice.Email, OwnerSubject: "",
	}
	if err := s.CreatePage(ctx, legacy); err != nil {
		t.Fatal(err)
	}

	list, err := s.ListPagesByOwner(ctx, alice, store.PageFilter{})
	if err != nil || len(list) != 1 {
		t.Fatalf("legacy page not visible to its creator: %v, %+v", err, list)
	}
	if _, err := s.GetPageForOwner(ctx, "legacy-1", alice); err != nil {
		t.Errorf("legacy get: %v", err)
	}
	if _, err := s.GetPageForOwner(ctx, "legacy-1", bob); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("legacy page leaked to another user: %v", err)
	}
}

func TestTokenLifecycle(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	tok := store.Token{
		ID: "tok1", Name: "laptop", Hash: "hash-1", OwnerSubject: alice.Subject,
		OwnerLogin: alice.Login, OwnerEmail: alice.Email, CreatedAt: now,
	}
	if err := s.CreateToken(ctx, tok); err != nil {
		t.Fatal(err)
	}

	got, err := s.GetToken(ctx, "tok1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Hash != "hash-1" || got.Name != "laptop" || got.OwnerEmail != alice.Email {
		t.Fatalf("token mismatch: %+v", got)
	}
	if got.LastUsedAt != nil || got.ExpiresAt != nil || got.RevokedAt != nil {
		t.Fatalf("unset timestamps must be nil: %+v", got)
	}
	if got.Revoked(now) {
		t.Error("fresh token must not read as revoked")
	}

	if _, err := s.GetToken(ctx, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("missing token: got %v", err)
	}

	used := now.Add(time.Minute)
	if err := s.TouchToken(ctx, "tok1", used); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetToken(ctx, "tok1")
	if got.LastUsedAt == nil || !got.LastUsedAt.Equal(used) {
		t.Fatalf("last_used_at = %v, want %v", got.LastUsedAt, used)
	}

	// Rotation swaps the secret and clears the old usage history.
	if err := s.UpdateTokenHash(ctx, "tok1", alice.Subject, "hash-2"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetToken(ctx, "tok1")
	if got.Hash != "hash-2" || got.LastUsedAt != nil {
		t.Fatalf("after rotate: %+v", got)
	}

	if err := s.RevokeToken(ctx, "tok1", alice.Subject); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetToken(ctx, "tok1")
	if got.RevokedAt == nil || !got.Revoked(time.Now()) {
		t.Fatalf("revoke did not stick: %+v", got)
	}
	// Revoking twice is not an error the caller can act on, but it must not
	// silently claim success on a row it did not change.
	if err := s.RevokeToken(ctx, "tok1", alice.Subject); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("double revoke: got %v", err)
	}

	if err := s.DeleteToken(ctx, "tok1", alice.Subject); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetToken(ctx, "tok1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("token survived delete: %v", err)
	}
}

func TestTokenExpiry(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	past := now.Add(-time.Hour)

	if err := s.CreateToken(ctx, store.Token{
		ID: "expired", Hash: "h", OwnerSubject: alice.Subject,
		CreatedAt: now.Add(-2 * time.Hour), ExpiresAt: &past,
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetToken(ctx, "expired")
	if err != nil {
		t.Fatal(err)
	}
	if got.ExpiresAt == nil || !got.ExpiresAt.Equal(past) {
		t.Fatalf("expires_at round trip: %+v", got.ExpiresAt)
	}
	if !got.Revoked(now) {
		t.Error("expired token must read as revoked")
	}
}

func TestTokenOwnerIsolation(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	if err := s.CreateToken(ctx, store.Token{
		ID: "bobs", Hash: "h", OwnerSubject: bob.Subject, CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	list, err := s.ListTokensByOwner(ctx, alice.Subject)
	if err != nil || len(list) != 0 {
		t.Fatalf("alice sees bob's tokens: %v, %+v", err, list)
	}
	if err := s.UpdateTokenHash(ctx, "bobs", alice.Subject, "x"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("cross-owner rotate: got %v", err)
	}
	if err := s.RevokeToken(ctx, "bobs", alice.Subject); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("cross-owner revoke: got %v", err)
	}
	if err := s.DeleteToken(ctx, "bobs", alice.Subject); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("cross-owner delete: got %v", err)
	}
}

func TestPageSessionRoundTripAndFilter(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	mk := func(id, owner, src, sid, title string) store.Page {
		return store.Page{
			ID: id, Content: []byte("x"), ContentType: "text/html; charset=utf-8",
			SizeBytes: 1, CreatedAt: now, CreatedBy: owner + "@example.org",
			OwnerSubject:  "sub-" + owner,
			SessionSource: src, SessionID: sid, SessionTitle: title,
		}
	}
	for _, p := range []store.Page{
		mk("a1", "alice", "t3code", "thread-1", "My thread"),
		mk("a2", "alice", "t3code", "thread-1", "My thread"),
		mk("a3", "alice", "t3code", "thread-2", ""),
		mk("a4", "alice", "claude-code", "thread-1", ""),
		mk("a5", "alice", "", "", ""),
		mk("b1", "bob", "t3code", "thread-1", "Bob's"),
	} {
		if err := s.CreatePage(ctx, p); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.GetPage(ctx, "a1")
	if err != nil {
		t.Fatal(err)
	}
	if got.SessionSource != "t3code" || got.SessionID != "thread-1" || got.SessionTitle != "My thread" {
		t.Fatalf("GetPage round-trip: %+v", got)
	}
	got, err = s.GetPageForOwner(ctx, "a1", alice)
	if err != nil || got.SessionID != "thread-1" {
		t.Fatalf("GetPageForOwner round-trip: %v, %+v", err, got)
	}

	all, err := s.ListPagesByOwner(ctx, alice, store.PageFilter{})
	if err != nil || len(all) != 5 {
		t.Fatalf("unfiltered list: %v, %d", err, len(all))
	}
	filtered, err := s.ListPagesByOwner(ctx, alice,
		store.PageFilter{SessionSource: "t3code", SessionID: "thread-1"})
	if err != nil || len(filtered) != 2 {
		t.Fatalf("filtered list: %v, %d", err, len(filtered))
	}
	for _, p := range filtered {
		if p.SessionSource != "t3code" || p.SessionID != "thread-1" || p.SessionTitle != "My thread" {
			t.Errorf("filter leaked %+v", p)
		}
		if p.OwnerSubject != alice.Subject {
			t.Errorf("filter leaked another owner's page: %+v", p)
		}
	}
}

// An owner without email or login has only its subject to match legacy rows
// on: the label list degrades to a one-element slice.
func TestLegacyLabelsFallBackToSubject(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	mk := func(id, createdBy string) {
		if err := s.CreatePage(ctx, store.Page{
			ID: id, Content: []byte("x"), ContentType: "text/html; charset=utf-8", SizeBytes: 1,
			CreatedAt: now, CreatedBy: createdBy,
		}); err != nil {
			t.Fatal(err)
		}
	}
	mk("by-subject", "sub-carol")
	mk("by-email", "carol@example.org")

	carol := store.Owner{Subject: "sub-carol"}
	list, err := s.ListPagesByOwner(ctx, carol, store.PageFilter{})
	if err != nil || len(list) != 1 || list[0].ID != "by-subject" {
		t.Fatalf("subject-only owner: %v, %+v", err, list)
	}
	if _, err := s.GetPageForOwner(ctx, "by-email", carol); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("subject-only owner reached email-labelled page: %v", err)
	}
}

// The session filter narrows the owner predicate, never replaces it, and it
// applies as soon as either half is set.
func TestSessionFilterAndedWithOwner(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	for _, p := range []store.Page{
		{ID: "mine", OwnerSubject: alice.Subject, CreatedBy: alice.Email, SessionSource: "t3code", SessionID: "s1"},
		{ID: "legacy", CreatedBy: alice.Email, SessionSource: "t3code", SessionID: "s1"},
		{ID: "theirs", OwnerSubject: bob.Subject, CreatedBy: bob.Email, SessionSource: "t3code", SessionID: "s1"},
		{ID: "ungrouped", OwnerSubject: alice.Subject, CreatedBy: alice.Email},
	} {
		p.Content, p.ContentType, p.SizeBytes, p.CreatedAt = []byte("x"), "text/html; charset=utf-8", 1, now
		if err := s.CreatePage(ctx, p); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.ListPagesByOwner(ctx, alice, store.PageFilter{SessionSource: "t3code", SessionID: "s1"})
	if err != nil || len(got) != 2 || got[0].ID != "legacy" || got[1].ID != "mine" {
		t.Fatalf("filtered: %v, %+v", err, got)
	}
	// Only the id set: still filters (source must then be empty).
	got, err = s.ListPagesByOwner(ctx, alice, store.PageFilter{SessionID: "s1"})
	if err != nil || len(got) != 0 {
		t.Fatalf("id-only filter: %v, %+v", err, got)
	}
	// Only the source set: id must be empty, so grouped pages are excluded.
	got, err = s.ListPagesByOwner(ctx, alice, store.PageFilter{SessionSource: "t3code"})
	if err != nil || len(got) != 0 {
		t.Fatalf("source-only filter: %v, %+v", err, got)
	}
}

func newWebSession(id, subject string, created time.Time, ttl time.Duration) store.WebSession {
	return store.WebSession{
		ID: id, SecretHash: "hash-" + id, Subject: subject, Email: subject + "@example.org",
		Login: subject, CreatedAt: created, AuthTime: created, LastSeenAt: created,
		ExpiresAt: created.Add(ttl), UserAgent: "test-agent",
	}
}

func TestWebSessionLifecycle(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	w := newWebSession("s1", "alice", now, time.Hour)
	if err := s.CreateSession(ctx, w); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(ctx, w); err == nil {
		t.Fatal("duplicate session id must be rejected")
	}
	got, err := s.GetSession(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if got.SecretHash != w.SecretHash || got.Subject != "alice" || got.UserAgent != "test-agent" ||
		!got.AuthTime.Equal(now) || !got.ExpiresAt.Equal(w.ExpiresAt) || got.RevokedAt != nil {
		t.Fatalf("get mismatch: %+v", got)
	}
	if _, err := s.GetSession(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing session: got %v", err)
	}

	later := now.Add(5 * time.Minute)
	if err := s.TouchSession(ctx, "s1", later); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetSession(ctx, "s1")
	if !got.LastSeenAt.Equal(later) || !got.AuthTime.Equal(now) {
		t.Fatalf("touch must move last_seen only: %+v", got)
	}
}

func TestWebSessionListScoping(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	for _, w := range []store.WebSession{
		newWebSession("a-old", "alice", now.Add(-2*time.Minute), time.Hour),
		newWebSession("a-new", "alice", now.Add(-time.Minute), time.Hour),
		newWebSession("a-expired", "alice", now.Add(-3*time.Hour), time.Hour),
		newWebSession("a-revoked", "alice", now.Add(-time.Minute), time.Hour),
		newWebSession("b-1", "bob", now.Add(-time.Minute), time.Hour),
	} {
		if err := s.CreateSession(ctx, w); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RevokeSession(ctx, "a-revoked"); err != nil {
		t.Fatal(err)
	}

	list, err := s.ListSessions(ctx, "alice", now)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != "a-new" || list[1].ID != "a-old" {
		t.Fatalf("alice list (active, newest first): %+v", list)
	}
	all, err := s.ListAllSessions(ctx, now)
	if err != nil || len(all) != 3 {
		t.Fatalf("all: %v, %d entries", err, len(all))
	}
}

func TestWebSessionRevoke(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	for _, w := range []store.WebSession{
		newWebSession("a1", "alice", now, time.Hour),
		newWebSession("a2", "alice", now, time.Hour),
		newWebSession("b1", "bob", now, time.Hour),
	} {
		if err := s.CreateSession(ctx, w); err != nil {
			t.Fatal(err)
		}
	}

	// Scoped revoke: another subject's id reads as absent.
	if err := s.RevokeSessionForSubject(ctx, "b1", "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cross-subject revoke: got %v, want ErrNotFound", err)
	}
	if got, _ := s.GetSession(ctx, "b1"); got.RevokedAt != nil {
		t.Fatal("bob's session must be untouched")
	}
	if err := s.RevokeSessionForSubject(ctx, "a1", "alice"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetSession(ctx, "a1"); got.RevokedAt == nil {
		t.Fatal("a1 not revoked")
	}
	if err := s.RevokeSessionForSubject(ctx, "a1", "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("double revoke: got %v", err)
	}

	// Unscoped revoke.
	if err := s.RevokeSession(ctx, "b1"); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeSession(ctx, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing revoke: got %v", err)
	}

	// Revoke all for subject counts only live rows.
	n, err := s.RevokeSessionsForSubject(ctx, "alice")
	if err != nil || n != 1 {
		t.Fatalf("revoke all: %v, n=%d (want 1: a2 only)", err, n)
	}
}

func TestDeleteExpiredSessions(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	if err := s.CreateSession(ctx, newWebSession("old", "alice", now.Add(-10*24*time.Hour), time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(ctx, newWebSession("live", "alice", now, time.Hour)); err != nil {
		t.Fatal(err)
	}
	n, err := s.DeleteExpiredSessions(ctx, now.Add(-7*24*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("delete expired: %v, n=%d", err, n)
	}
	if _, err := s.GetSession(ctx, "old"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old session still present: %v", err)
	}
	if _, err := s.GetSession(ctx, "live"); err != nil {
		t.Fatal(err)
	}
}

// An owner with no identity at all gives an empty label slice, which sqlc
// expands to IN (NULL). The query must stay valid and never reach pages that
// belong to a real subject.
func TestEmptyLegacyLabelsStayValid(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	if err := s.CreatePage(ctx, store.Page{
		ID: "owned", Content: []byte("x"), ContentType: "text/html; charset=utf-8", SizeBytes: 1,
		CreatedAt: now, CreatedBy: "x", OwnerSubject: "sub-x",
	}); err != nil {
		t.Fatal(err)
	}
	nobody := store.Owner{}
	got, err := s.ListPagesByOwner(ctx, nobody, store.PageFilter{})
	if err != nil || len(got) != 0 {
		t.Fatalf("empty owner list: %v, %+v", err, got)
	}
	if _, err := s.GetPageForOwner(ctx, "owned", nobody); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("empty owner reached owned page: %v", err)
	}
	if n, err := s.PrunePagesForOwner(ctx, now.Add(time.Hour), nobody); err != nil || n != 0 {
		t.Errorf("empty owner prune: %v, n=%d", err, n)
	}
}

// An owner with several legacy labels combined with a session filter exercises
// the expanded IN list next to numbered parameters.
func TestSessionFilterWithManyLegacyLabels(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	for _, p := range []store.Page{
		{ID: "by-email", CreatedBy: alice.Email, SessionSource: "t3code", SessionID: "s1"},
		{ID: "by-login", CreatedBy: alice.Login, SessionSource: "t3code", SessionID: "s1"},
		{ID: "by-subject", CreatedBy: alice.Subject, SessionSource: "t3code", SessionID: "s1"},
		{ID: "other-session", CreatedBy: alice.Login, SessionSource: "t3code", SessionID: "s2"},
		{ID: "bobs", CreatedBy: bob.Login, SessionSource: "t3code", SessionID: "s1"},
	} {
		p.Content, p.ContentType, p.SizeBytes, p.CreatedAt = []byte("x"), "text/html; charset=utf-8", 1, now
		if err := s.CreatePage(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.ListPagesByOwner(ctx, alice, store.PageFilter{SessionSource: "t3code", SessionID: "s1"})
	if err != nil || len(got) != 3 {
		t.Fatalf("filtered with 3 labels: %v, %+v", err, got)
	}
	for _, p := range got {
		if p.ID == "bobs" || p.ID == "other-session" {
			t.Errorf("leaked %s", p.ID)
		}
	}
}
