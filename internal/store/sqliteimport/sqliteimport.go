// Package sqliteimport copies the data of a legacy SQLite page-report database
// into the Postgres database the server now uses. It exists only for the
// one-off `pr-server import-sqlite` command; it is the sole user of the SQLite
// driver and must not be imported by anything else.
package sqliteimport

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "modernc.org/sqlite"

	"github.com/dusan/page-report/internal/store"
)

// Counts reports how many rows were copied.
type Counts struct {
	Pages  int64
	Tokens int64
}

// Run copies pages and api_tokens from the SQLite file at from into the
// Postgres database behind cfg, in one transaction. It applies migrations to
// the target first and refuses to run when the target already holds pages or
// tokens. The SQLite file is opened read-only and may be at any of the old
// migration versions 1 to 4: columns that did not exist yet become ”.
func Run(ctx context.Context, cfg *pgxpool.Config, from string, out io.Writer) (Counts, error) {
	lite, err := openReadOnly(from)
	if err != nil {
		return Counts{}, err
	}
	defer lite.Close()

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return Counts{}, fmt.Errorf("open postgres: %w", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return Counts{}, fmt.Errorf("connect to postgres: %w", err)
	}
	if err := store.Migrate(ctx, pool); err != nil {
		return Counts{}, err
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return Counts{}, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for _, table := range []string{"pages", "api_tokens"} {
		var has bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+table+")").Scan(&has); err != nil {
			return Counts{}, fmt.Errorf("check target %s: %w", table, err)
		}
		if has {
			return Counts{}, fmt.Errorf("target table %s is not empty; refusing to import", table)
		}
	}

	var c Counts
	if c.Pages, err = copyPages(ctx, tx, lite); err != nil {
		return Counts{}, err
	}
	if c.Tokens, err = copyTokens(ctx, tx, lite); err != nil {
		return Counts{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Counts{}, fmt.Errorf("commit: %w", err)
	}
	fmt.Fprintf(out, "imported %d pages and %d api tokens\n", c.Pages, c.Tokens)
	return c, nil
}

func openReadOnly(path string) (*sql.DB, error) {
	dsn := (&url.URL{Scheme: "file", Opaque: url.PathEscape(path), RawQuery: "mode=ro"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	// Opening is lazy; force it so a missing file fails here, not mid-copy.
	var n int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master").Scan(&n); err != nil {
		db.Close()
		return nil, fmt.Errorf("read sqlite %s: %w", path, err)
	}
	return db, nil
}

func tableExists(db *sql.DB, table string) (bool, error) {
	var n int
	err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&n)
	return n > 0, err
}

func columns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query("SELECT name FROM pragma_table_info(?)", table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		cols[n] = true
	}
	return cols, rows.Err()
}

// selectList returns the select expression for column name: the column itself
// when present, else the literal fallback.
func selectList(have map[string]bool, name, fallback string) string {
	if have[name] {
		return name
	}
	return fallback + " AS " + name
}

func unix(n int64) time.Time { return time.Unix(n, 0).UTC() }

func unixPtr(n sql.NullInt64) *time.Time {
	if !n.Valid {
		return nil
	}
	t := unix(n.Int64)
	return &t
}

func copyPages(ctx context.Context, tx pgx.Tx, lite *sql.DB) (int64, error) {
	have, err := columns(lite, "pages")
	if err != nil {
		return 0, fmt.Errorf("inspect pages: %w", err)
	}
	if len(have) == 0 {
		return 0, fmt.Errorf("sqlite database has no pages table; is it a page-report database?")
	}
	rows, err := lite.QueryContext(ctx, "SELECT id, title, content, content_type, size_bytes, created_at, created_by, "+
		selectList(have, "owner_subject", "''")+", "+
		selectList(have, "session_source", "''")+", "+
		selectList(have, "session_id", "''")+", "+
		selectList(have, "session_title", "''")+" FROM pages ORDER BY created_at, id")
	if err != nil {
		return 0, fmt.Errorf("read pages: %w", err)
	}
	defer rows.Close()

	src := pgx.CopyFromFunc(func() ([]any, error) {
		if !rows.Next() {
			return nil, rows.Err()
		}
		var (
			id, title, ctype, by, owner, ssrc, sid, stitle string
			content                                        []byte
			size, created                                  int64
		)
		if err := rows.Scan(&id, &title, &content, &ctype, &size, &created, &by,
			&owner, &ssrc, &sid, &stitle); err != nil {
			return nil, err
		}
		return []any{id, title, content, ctype, size, unix(created), by, owner, ssrc, sid, stitle}, nil
	})
	n, err := tx.CopyFrom(ctx, pgx.Identifier{"pages"}, []string{
		"id", "title", "content", "content_type", "size_bytes", "created_at", "created_by",
		"owner_subject", "session_source", "session_id", "session_title",
	}, src)
	if err != nil {
		return 0, fmt.Errorf("copy pages: %w", err)
	}
	return n, nil
}

func copyTokens(ctx context.Context, tx pgx.Tx, lite *sql.DB) (int64, error) {
	ok, err := tableExists(lite, "api_tokens")
	if err != nil {
		return 0, fmt.Errorf("inspect api_tokens: %w", err)
	}
	if !ok {
		return 0, nil // schema version 1 predates tokens
	}
	rows, err := lite.QueryContext(ctx, `SELECT id, name, token_hash, owner_subject, owner_login, owner_email,
		created_at, last_used_at, expires_at, revoked_at FROM api_tokens ORDER BY created_at, id`)
	if err != nil {
		return 0, fmt.Errorf("read api_tokens: %w", err)
	}
	defer rows.Close()

	src := pgx.CopyFromFunc(func() ([]any, error) {
		if !rows.Next() {
			return nil, rows.Err()
		}
		var (
			id, name, hash, subject, login, email string
			created                               int64
			used, expires, revoked                sql.NullInt64
		)
		if err := rows.Scan(&id, &name, &hash, &subject, &login, &email,
			&created, &used, &expires, &revoked); err != nil {
			return nil, err
		}
		return []any{id, name, hash, subject, login, email, unix(created),
			unixPtr(used), unixPtr(expires), unixPtr(revoked)}, nil
	})
	n, err := tx.CopyFrom(ctx, pgx.Identifier{"api_tokens"}, []string{
		"id", "name", "token_hash", "owner_subject", "owner_login", "owner_email",
		"created_at", "last_used_at", "expires_at", "revoked_at",
	}, src)
	if err != nil {
		return 0, fmt.Errorf("copy api_tokens: %w", err)
	}
	return n, nil
}
