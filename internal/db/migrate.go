package db

import (
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Migrate applies all pending up-migrations against the given pool. The schema
// is unified (one Postgres database, FKs across what used to be 14 separate
// SQLite files), so the migration order is fixed by file numbering and matters
// — parents before children.
//
// Contract: a database at a schema version newer than this binary embeds is
// tolerated with one WARNING log and Migrate returns nil (migrations are
// additive; this happens on image rollback). A dirty schema is refused with an
// actionable error naming the current version, the highest embedded version
// and the manual remedy. Migrate never runs Down, Steps or Force. Re-running
// with no pending versions returns nil.
func Migrate(pool *sql.DB) error {
	return migrateUp(pool, migrationsFS)
}

// migrateUp is Migrate against an injectable migrations filesystem (the seam
// the tolerance tests use to present a truncated source). Behaviourally
// identical to running Migrate directly on migrationsFS.
func migrateUp(pool *sql.DB, fsys fs.FS) error {
	src, err := iofs.New(fsys, "migrations")
	if err != nil {
		return fmt.Errorf("load migrations: %w", err)
	}
	driver, err := postgres.WithInstance(pool, &postgres.Config{})
	if err != nil {
		return fmt.Errorf("migrate driver: %w", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "postgres", driver)
	if err != nil {
		return fmt.Errorf("migrate init: %w", err)
	}
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("migrate up: %w", err)
	}
	return nil
}
