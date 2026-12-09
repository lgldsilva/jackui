package db_test

import (
	"context"
	"os"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// TestMigration0028RoundTrip locks the 0028 down→up round trip: the down
// removes downloads.archived_at and publication_intent_archives, the up
// restores them (re-runnable).
func TestMigration0028RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	down, err := os.ReadFile("migrations/0028_archive_items.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile("migrations/0028_archive_items.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	check := func(stage string, want bool) {
		t.Helper()
		var nullable string
		err := pool.QueryRowContext(ctx, `SELECT is_nullable FROM information_schema.columns
		 WHERE table_schema = current_schema() AND table_name = 'downloads' AND column_name = 'archived_at'`).Scan(&nullable)
		if present := err == nil; present != want {
			t.Fatalf("%s: downloads.archived_at present=%t, want %t (err=%v)", stage, present, want, err)
		}
		if want && nullable != "YES" {
			t.Fatalf("%s: downloads.archived_at must be nullable", stage)
		}
		var table bool
		if err := pool.QueryRowContext(ctx, `SELECT to_regclass('publication_intent_archives') IS NOT NULL`).Scan(&table); err != nil {
			t.Fatal(err)
		}
		if table != want {
			t.Fatalf("%s: publication_intent_archives present=%t, want %t", stage, table, want)
		}
	}
	check("after migrate", true)
	if _, err := pool.ExecContext(ctx, string(down)); err != nil {
		t.Fatalf("down 0028: %v", err)
	}
	check("after down", false)
	if _, err := pool.ExecContext(ctx, string(up)); err != nil {
		t.Fatalf("up 0028 again: %v", err)
	}
	check("after up", true)
	if _, err := pool.ExecContext(ctx, string(up)); err != nil {
		t.Fatalf("up 0028 must be re-runnable: %v", err)
	}
}
