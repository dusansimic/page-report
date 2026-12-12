package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/dusan/page-report/internal/store"
)

func rawDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", fmt.Sprintf("file:%s?_pragma=foreign_keys(ON)", path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func gooseVersions(t *testing.T, db *sql.DB) []int64 {
	t.Helper()
	rows, err := db.Query(`SELECT version_id FROM goose_db_version WHERE is_applied ORDER BY version_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}

func wantVersions(t *testing.T, got []int64, max int64) {
	t.Helper()
	if int64(len(got)) != max+1 {
		t.Fatalf("goose versions = %v, want 0..%d", got, max)
	}
	for i, v := range got {
		if v != int64(i) {
			t.Fatalf("goose versions = %v, want 0..%d", got, max)
		}
	}
}

// seedGolangMigrate builds a database exactly as the golang-migrate era
// produced it: the original four migration files, then its bookkeeping table.
func seedGolangMigrate(t *testing.T, path string, version int, dirty bool) {
	t.Helper()
	db := rawDB(t, path)
	files, err := filepath.Glob("testdata/0000*.up.sql")
	if err != nil || len(files) != 4 {
		t.Fatalf("fixtures: %v, %v", files, err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(b)); err != nil {
			t.Fatalf("apply %s: %v", f, err)
		}
	}
	// Same DDL golang-migrate's sqlite driver writes.
	for _, q := range []string{
		`CREATE TABLE schema_migrations (version uint64, dirty bool)`,
		`CREATE UNIQUE INDEX version_unique ON schema_migrations (version)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO schema_migrations (version, dirty) VALUES (?, ?)`, version, dirty); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Unix()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		// Legacy rows: created before owner_subject and session columns existed.
		{`INSERT INTO pages (id, title, content, size_bytes, created_at, created_by) VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{"legacy-email", "old", []byte("<p>old</p>"), 10, now, alice.Email}},
		{`INSERT INTO pages (id, title, content, size_bytes, created_at, created_by) VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{"legacy-bob", "bobs old", []byte("<p>b</p>"), 8, now, bob.Login}},
		{`INSERT INTO pages (id, title, content, size_bytes, created_at, created_by, owner_subject, session_source, session_id, session_title)
		  VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{"owned", "new", []byte("<p>n</p>"), 8, now, alice.Email, alice.Subject, "t3code", "s1", "Thread"}},
		{`INSERT INTO api_tokens (id, name, token_hash, owner_subject, owner_login, owner_email, created_at)
		  VALUES (?, ?, ?, ?, ?, ?, ?)`,
			[]any{"tok1", "laptop", "hash", alice.Subject, alice.Login, alice.Email, now}},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
}

func TestMigrateFreshDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fresh.db")
	s, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()

	db := rawDB(t, path)
	wantVersions(t, gooseVersions(t, db), 6)
	for _, table := range []string{"pages", "api_tokens", "web_sessions"} {
		if _, err := db.Exec("SELECT * FROM " + table); err != nil {
			t.Errorf("table %s: %v", table, err)
		}
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = 'idx_pages_legacy_created_by'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("legacy index missing: %v, n=%d", err, n)
	}
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = 'schema_migrations'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("fresh db must not grow a golang-migrate table: %v, n=%d", err, n)
	}

	// Reopening is a no-op.
	s, err = store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	wantVersions(t, gooseVersions(t, db), 6)
}

func TestMigrateAdoptsGolangMigrateDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	seedGolangMigrate(t, path, 4, false)

	ctx := context.Background()
	s, err := store.Open(ctx, path)
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	defer s.Close()

	db := rawDB(t, path)
	wantVersions(t, gooseVersions(t, db), 6)
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM schema_migrations`).Scan(&n); err != nil || n != 1 {
		t.Errorf("schema_migrations must stay in place: %v, n=%d", err, n)
	}

	// Data intact, ownership queries work against old rows.
	list, err := s.ListPagesByOwner(ctx, alice, store.PageFilter{})
	if err != nil || len(list) != 2 {
		t.Fatalf("alice list: %v, %+v", err, list)
	}
	got, err := s.GetPageForOwner(ctx, "legacy-email", alice)
	if err != nil || string(got.Content) != "<p>old</p>" || got.OwnerSubject != "" {
		t.Fatalf("legacy page: %v, %+v", err, got)
	}
	if _, err := s.GetPageForOwner(ctx, "legacy-bob", alice); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("legacy page leaked: %v", err)
	}
	filtered, err := s.ListPagesByOwner(ctx, alice, store.PageFilter{SessionSource: "t3code", SessionID: "s1"})
	if err != nil || len(filtered) != 1 || filtered[0].ID != "owned" {
		t.Fatalf("session filter: %v, %+v", err, filtered)
	}
	tok, err := s.GetToken(ctx, "tok1")
	if err != nil || tok.Hash != "hash" || tok.OwnerSubject != alice.Subject {
		t.Fatalf("token: %v, %+v", err, tok)
	}

	// The new tables work.
	now := time.Now().UTC().Truncate(time.Second)
	if err := s.CreateSession(ctx, newWebSession("w1", "alice", now, time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSession(ctx, "w1"); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateRefusesDirtyGolangMigrateDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dirty.db")
	seedGolangMigrate(t, path, 4, true)

	s, err := store.Open(context.Background(), path)
	if err == nil {
		s.Close()
		t.Fatal("dirty legacy database must not open")
	}
	if !strings.Contains(err.Error(), "dirty") {
		t.Errorf("error should explain the dirty state: %v", err)
	}
	// Nothing was changed: goose has no version table yet.
	var n int
	db := rawDB(t, path)
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = 'goose_db_version'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("dirty db must be left alone: %v, n=%d", err, n)
	}
}
