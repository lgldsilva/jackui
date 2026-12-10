package db_test

import (
	"context"
	"database/sql"
	"os"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// TestAtRestMigrationsRoundTrip locks the 0030–0035 at-rest schema: the tables
// exist after the embedded migration, the down files remove exactly them in
// reverse order, and the up files recreate them. It needs a test database and
// skips otherwise, like the other migration tests.
func TestAtRestMigrationsRoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	ctx := context.Background()
	tables := []string{
		"atrest_users",
		"atrest_scopes",
		"atrest_recipients",
		"atrest_shares",
		"atrest_jobs",
		"atrest_audit",
	}
	present := func(want bool) {
		t.Helper()
		for _, name := range tables {
			var exists bool
			if err := pool.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.tables
				WHERE table_schema = current_schema() AND table_name = $1)`, name).Scan(&exists); err != nil {
				t.Fatal(err)
			}
			if exists != want {
				t.Fatalf("table %s exists=%v, want %v", name, exists, want)
			}
		}
	}
	present(true)

	down := []string{
		"migrations/0035_atrest_rotation_audit.down.sql",
		"migrations/0034_atrest_jobs.down.sql",
		"migrations/0033_atrest_shares.down.sql",
		"migrations/0032_atrest_recipients.down.sql",
		"migrations/0031_atrest_scopes.down.sql",
		"migrations/0030_atrest_identities.down.sql",
	}
	up := []string{
		"migrations/0030_atrest_identities.up.sql",
		"migrations/0031_atrest_scopes.up.sql",
		"migrations/0032_atrest_recipients.up.sql",
		"migrations/0033_atrest_shares.up.sql",
		"migrations/0034_atrest_jobs.up.sql",
		"migrations/0035_atrest_rotation_audit.up.sql",
	}
	for _, path := range down {
		execSQLFile(t, pool, ctx, path)
	}
	present(false)
	for _, path := range up {
		execSQLFile(t, pool, ctx, path)
	}
	present(true)
	// The up files are re-runnable (CREATE TABLE IF NOT EXISTS everywhere).
	for _, path := range up {
		execSQLFile(t, pool, ctx, path)
	}

	// The user foreign keys must match users.id's BIGINT, or inserts would fail
	// only at runtime.
	var mismatched int
	if err := pool.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema = current_schema()
		  AND ((table_name = 'atrest_users' AND column_name = 'user_id')
		    OR (table_name IN ('atrest_recipients','atrest_shares')
		        AND column_name IN ('user_id','owner_user_id','recipient_user_id')))
		  AND data_type <> 'bigint'`).Scan(&mismatched); err != nil {
		t.Fatal(err)
	}
	if mismatched != 0 {
		t.Fatalf("%d user-id columns are not bigint", mismatched)
	}
}

// execSQLFile runs one migration file against the isolated database.
func execSQLFile(t *testing.T, pool *sql.DB, ctx context.Context, path string) {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.ExecContext(ctx, string(body)); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}
