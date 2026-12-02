package db

import (
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log"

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
	// Never m.Close(): the postgres driver's Close closes the *sql.DB passed to
	// WithInstance (database/postgres/postgres.go in v4.20.1), which would kill
	// the server's pool right after the migration.
	// Branch order is part of the contract: fresh → error → dirty → newer.
	version, dirty, err := m.Version()
	switch {
	case errors.Is(err, migrate.ErrNilVersion):
		// Fresh database: nothing to compare, go straight to Up.
	case err != nil:
		return fmt.Errorf("read schema version: %w", err)
	case dirty:
		return dirtySchemaError(version, fsys)
	default:
		latest, lerr := latestMigrationVersion(fsys)
		if lerr != nil {
			return fmt.Errorf("read embedded migrations: %w", lerr)
		}
		if version > latest {
			log.Printf("WARNING: schema version %d is newer than this binary's %d — migrations are additive; roll this deployment forward to a release that embeds version %d (image rollback kept the newer schema)", version, latest, version)
			return nil
		}
	}
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("migrate up: %w", err)
	}
	return nil
}

// dirtySchemaError builds the actionable refusal for a dirty schema: the
// current version, the highest version of the fsys source under test (never
// LatestMigrationVersion, which would lie for a rolled-back binary) and the
// manual two-branch remedy, worded identically to the runbook in docs/CICD.md.
func dirtySchemaError(version uint, fsys fs.FS) error {
	latest, err := latestMigrationVersion(fsys)
	if err != nil {
		return fmt.Errorf("read embedded migrations: %w", err)
	}
	return fmt.Errorf("schema version %d is dirty (a migration failed): the highest version this binary embeds is %d; "+
		"golang-migrate records (target, dirty=true) when a migration fails, so first SELECT version, dirty FROM schema_migrations; "+
		"and inspect the failed migration's DDL by hand; then "+
		"(a) DDL fully applied → UPDATE schema_migrations SET dirty = false; (the row stays at the failed version — the equivalent of force <version>); "+
		"(b) DDL fully reverted → UPDATE schema_migrations SET version = <previous>, dirty = false; (the equivalent of force <previous>, so the next boot re-applies it); "+
		"never point version at a migration whose DDL is NOT fully applied, and never skip a migration that IS applied; this binary never runs Down or Force for you",
		version, latest)
}
