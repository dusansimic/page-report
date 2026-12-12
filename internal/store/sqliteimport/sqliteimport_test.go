package sqliteimport_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/dusan/page-report/internal/store"
	"github.com/dusan/page-report/internal/store/sqliteimport"
	"github.com/dusan/page-report/internal/store/storetest"
)

var alice = store.Owner{Subject: "sub-alice", Email: "alice@example.org", Login: "alice"}

// legacyDB builds a SQLite database at the given old schema version (1 to 4)
// by applying the original migration SQL kept in testdata/.
func legacyDB(t *testing.T, version int) (path string, created int64) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	files, err := filepath.Glob("testdata/*.up.sql")
	if err != nil || len(files) != 4 {
		t.Fatalf("fixture migrations: %v, %v", err, files)
	}
	for _, f := range files[:version] {
		sqlText, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(sqlText)); err != nil {
			t.Fatalf("apply %s: %v", f, err)
		}
	}

	created = time.Now().UTC().Add(-time.Hour).Truncate(time.Second).Unix()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO pages (id, title, content, content_type, size_bytes, created_at, created_by)
		VALUES ('old1', 'legacy report', ?, 'text/html; charset=utf-8', 13, ?, ?)`,
		[]byte("<html></html>"), created, alice.Email)
	if version >= 3 {
		exec(`UPDATE pages SET owner_subject = ? WHERE id = 'old1'`, alice.Subject)
	}
	if version >= 4 {
		exec(`UPDATE pages SET session_source = 't3code', session_id = 'th-1', session_title = 'My thread' WHERE id = 'old1'`)
	}
	if version >= 2 {
		exec(`INSERT INTO api_tokens (id, name, token_hash, owner_subject, owner_login, owner_email,
			created_at, last_used_at, expires_at, revoked_at) VALUES
			('tok1', 'laptop', 'h1', ?, 'alice', ?, ?, ?, NULL, NULL),
			('tok2', 'old', 'h2', ?, 'alice', ?, ?, NULL, ?, ?)`,
			alice.Subject, alice.Email, created, created+60,
			alice.Subject, alice.Email, created, created+120, created+30)
	}
	return path, created
}

func TestImportAllVersions(t *testing.T) {
	for version := 1; version <= 4; version++ {
		t.Run(string(rune('0'+version)), func(t *testing.T) {
			path, created := legacyDB(t, version)
			cfg := storetest.Schema(t)
			ctx := context.Background()

			var out bytes.Buffer
			counts, err := sqliteimport.Run(ctx, cfg, path, &out)
			if err != nil {
				t.Fatal(err)
			}
			wantTokens := int64(0)
			if version >= 2 {
				wantTokens = 2
			}
			if counts.Pages != 1 || counts.Tokens != wantTokens {
				t.Fatalf("counts = %+v, want 1 page and %d tokens", counts, wantTokens)
			}
			if !strings.Contains(out.String(), "imported 1 pages") {
				t.Errorf("output = %q", out.String())
			}

			s, err := store.OpenConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()

			p, err := s.GetPage(ctx, "old1")
			if err != nil {
				t.Fatal(err)
			}
			if string(p.Content) != "<html></html>" || p.SizeBytes != 13 || p.CreatedBy != alice.Email ||
				!p.CreatedAt.Equal(time.Unix(created, 0)) || p.CreatedAt.Location() != time.UTC {
				t.Fatalf("page mismatch: %+v", p)
			}
			wantOwner, wantSrc := "", ""
			if version >= 3 {
				wantOwner = alice.Subject
			}
			if version >= 4 {
				wantSrc = "t3code"
			}
			if p.OwnerSubject != wantOwner || p.SessionSource != wantSrc {
				t.Errorf("owner/session = %q/%q, want %q/%q", p.OwnerSubject, p.SessionSource, wantOwner, wantSrc)
			}
			// Reachable by its owner whether matched on subject or created_by.
			if list, err := s.ListPagesByOwner(ctx, alice, store.PageFilter{}); err != nil || len(list) != 1 {
				t.Fatalf("owner list: %v, %+v", err, list)
			}

			if version < 2 {
				return
			}
			t1, err := s.GetToken(ctx, "tok1")
			if err != nil {
				t.Fatal(err)
			}
			if t1.LastUsedAt == nil || !t1.LastUsedAt.Equal(time.Unix(created+60, 0)) ||
				t1.ExpiresAt != nil || t1.RevokedAt != nil {
				t.Errorf("tok1 mismatch: %+v", t1)
			}
			t2, err := s.GetToken(ctx, "tok2")
			if err != nil {
				t.Fatal(err)
			}
			if t2.LastUsedAt != nil || t2.ExpiresAt == nil || t2.RevokedAt == nil ||
				!t2.RevokedAt.Equal(time.Unix(created+30, 0)) {
				t.Errorf("tok2 mismatch: %+v", t2)
			}
		})
	}
}

func TestImportRefusesNonEmptyTarget(t *testing.T) {
	path, _ := legacyDB(t, 4)
	cfg := storetest.Schema(t)
	ctx := context.Background()

	if _, err := sqliteimport.Run(ctx, cfg, path, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	_, err := sqliteimport.Run(ctx, cfg, path, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("second import: got %v, want refusal", err)
	}
}

// A failing copy must leave the target untouched.
func TestImportIsAtomic(t *testing.T) {
	path, _ := legacyDB(t, 4)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	// Two NUL-free but Postgres-invalid rows are hard to build; a text value in
	// a numeric column makes the scan of the second table fail instead.
	if _, err := db.Exec(`UPDATE api_tokens SET created_at = 'garbage' WHERE id = 'tok2'`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	cfg := storetest.Schema(t)
	ctx := context.Background()
	if _, err := sqliteimport.Run(ctx, cfg, path, &bytes.Buffer{}); err == nil {
		t.Fatal("expected import to fail")
	}
	s, err := store.OpenConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.GetPage(ctx, "old1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("pages were committed despite a failed import: %v", err)
	}
}

func TestImportMissingFile(t *testing.T) {
	cfg := storetest.Schema(t)
	_, err := sqliteimport.Run(context.Background(), cfg, filepath.Join(t.TempDir(), "nope.db"), &bytes.Buffer{})
	if err == nil {
		t.Fatal("expected error for a missing sqlite file")
	}
}
