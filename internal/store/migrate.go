package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"

	"github.com/dusan/page-report/migrations"
)

const (
	// gooseTable is goose's default version table name.
	gooseTable = "goose_db_version"
	// legacyTable is the version table of golang-migrate, which managed this
	// schema (versions 1-4) before goose took over.
	legacyTable = "schema_migrations"
)

// Migrate applies all pending goose migrations to db. Databases created by
// the golang-migrate era of this service are first adopted by bridgeLegacy.
func Migrate(ctx context.Context, db *sql.DB) error {
	if err := bridgeLegacy(ctx, db); err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrations.FS)
	if err != nil {
		return fmt.Errorf("init migrations: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	return nil
}

// bridgeLegacy adopts a database that golang-migrate migrated. Goose files
// 00001-00004 are the golang-migrate files verbatim, so if golang-migrate
// reached version N, versions 1..N are already applied: goose's version table
// is created and those versions are recorded, and goose then runs only the
// rest. It does nothing for fresh databases and for databases goose already
// manages. The legacy table stays in place; it is harmless.
func bridgeLegacy(ctx context.Context, db *sql.DB) error {
	legacy, err := tableExists(ctx, db, legacyTable)
	if err != nil {
		return err
	}
	if !legacy {
		return nil
	}
	managed, err := tableExists(ctx, db, gooseTable)
	if err != nil {
		return err
	}
	if managed {
		return nil
	}

	var version int64
	var dirty bool
	// golang-migrate keeps at most one row.
	err = db.QueryRowContext(ctx, `SELECT version, dirty FROM `+legacyTable+` LIMIT 1`).Scan(&version, &dirty)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // never migrated; goose starts from zero
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", legacyTable, err)
	}
	if dirty {
		return fmt.Errorf("%s says version %d is dirty: a previous migration failed halfway; "+
			"restore the database from a backup or repair it by hand, then clear the dirty flag "+
			"(UPDATE %s SET dirty = 0) and start again", legacyTable, version, legacyTable)
	}
	if version < 0 || version > 4 {
		return fmt.Errorf("%s has unexpected version %d (expected 0-4)", legacyTable, version)
	}

	store, err := database.NewStore(database.DialectSQLite3, gooseTable)
	if err != nil {
		return fmt.Errorf("init goose store: %w", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("bridge %s: %w", legacyTable, err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if err := store.CreateVersionTable(ctx, tx); err != nil {
		return fmt.Errorf("bridge %s: create version table: %w", legacyTable, err)
	}
	// Version 0 is goose's "initial" row, which a provider-created table has.
	for v := int64(0); v <= version; v++ {
		if err := store.Insert(ctx, tx, database.InsertRequest{Version: v}); err != nil {
			return fmt.Errorf("bridge %s: record version %d: %w", legacyTable, v, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("bridge %s: %w", legacyTable, err)
	}
	return nil
}

func tableExists(ctx context.Context, db *sql.DB, name string) (bool, error) {
	var n int
	err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("look up table %s: %w", name, err)
	}
	return n > 0, nil
}
