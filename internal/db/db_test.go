package db_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/db"
	"github.com/lgldsilva/jackui/internal/dbtest"
)

// Smoke test: dbtest.NewDB must hand back a pool whose private schema already
// ran the migrations (the unaccent extension is reachable), proving Open +
// Migrate + schema isolation work against a real Postgres.
func TestMigrateAndExtension(t *testing.T) {
	pool := dbtest.NewDB(t)

	var got string
	if err := pool.QueryRow(`SELECT unaccent('Pelé')`).Scan(&got); err != nil {
		t.Fatalf("unaccent: %v", err)
	}
	if got != "Pele" {
		t.Errorf("unaccent('Pelé') = %q, want %q", got, "Pele")
	}
}

// Open should surface an error (not hang) when the DSN points nowhere, within
// the backoff budget.
func TestOpenUnreachable(t *testing.T) {
	ctx := context.Background()
	_, err := db.Open(ctx, "postgres://nobody:nobody@127.0.0.1:1/none?sslmode=disable", 2*time.Second)
	if err == nil {
		t.Fatal("expected error for unreachable DSN")
	}
}

// TestMigration0018RoundTrip: 0018 is additive and isolated (node_instances
// plus its guards); down removes exactly those objects and up restores
// them.
func TestMigration0018RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	down, err := os.ReadFile("migrations/0018_node_instances.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile("migrations/0018_node_instances.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// The triggers die with the table; the functions must be dropped
	// explicitly, so the probe counts both guard functions and, while the
	// table exists, all three triggers.
	const probe = `SELECT
	 to_regclass('node_instances') IS NOT NULL,
	 (SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
	  WHERE p.proname IN ('node_instances_epoch_guard', 'node_instances_no_delete') AND n.nspname = current_schema()),
	 (SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal
	  AND tgname IN ('trg_node_instances_epoch_guard', 'trg_node_instances_no_delete', 'trg_node_instances_no_truncate')
	  AND tgrelid = COALESCE(to_regclass('node_instances'), 0))`
	check := func(stage string, wantTable, wantGuards bool) {
		t.Helper()
		var table bool
		var fns, trgs int
		if err := pool.QueryRowContext(ctx, probe).Scan(&table, &fns, &trgs); err != nil {
			t.Fatal(err)
		}
		wantFns, wantTrgs := 0, 0
		if wantGuards {
			wantFns, wantTrgs = 2, 3
		}
		if table != wantTable || fns != wantFns || trgs != wantTrgs {
			t.Fatalf("%s: table=%t functions=%d triggers=%d, want table=%t functions=%d triggers=%d", stage, table, fns, trgs, wantTable, wantFns, wantTrgs)
		}
	}
	check("after migrate", true, true)
	if _, err := pool.ExecContext(ctx, string(down)); err != nil {
		t.Fatalf("down 0018: %v", err)
	}
	check("after down", false, false)
	if _, err := pool.ExecContext(ctx, string(up)); err != nil {
		t.Fatalf("up 0018 again: %v", err)
	}
	check("after up", true, true)
}
