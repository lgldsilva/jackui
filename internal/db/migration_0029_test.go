package db_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// TestMigration0029RoundTrip locks the 0029 down→up round trip and the
// remote_dir check: ” and nested paths pass, empty/dot components and
// control characters are refused.
func TestMigration0029RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	down, err := os.ReadFile("migrations/0029_publication_pack_folders.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile("migrations/0029_publication_pack_folders.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	check := func(stage string, want bool) {
		t.Helper()
		var column, table bool
		if err := pool.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
		 WHERE table_schema = current_schema() AND table_name = 'publication_intents' AND column_name = 'remote_dir'),
		 to_regclass('publication_drive_folders') IS NOT NULL`).Scan(&column, &table); err != nil {
			t.Fatal(err)
		}
		if column != want || table != want {
			t.Fatalf("%s: remote_dir=%t folders=%t, want %t", stage, column, table, want)
		}
	}
	check("after migrate", true)
	// Evaluate the column's real CHECK expression (not a copy of it).
	var def string
	if err := pool.QueryRowContext(ctx, `SELECT pg_get_constraintdef(oid) FROM pg_constraint
	 WHERE conrelid = 'publication_intents'::regclass AND pg_get_constraintdef(oid) LIKE '%remote_dir%'`).Scan(&def); err != nil {
		t.Fatalf("remote_dir constraint: %v", err)
	}
	expr := strings.TrimPrefix(def, "CHECK ")
	for dir, ok := range map[string]bool{
		"": true, "Pack": true, "Pack/Season 1": true, "Pack/.hidden": true,
		"/Pack": false, "Pack/": false, "Pack//x": false, ".": false, "Pack/..": false, "Pack/./x": false, "Pa\x01ck": false,
	} {
		var got bool
		err := pool.QueryRowContext(ctx, `SELECT `+expr+` FROM (SELECT $1::text AS remote_dir) t`, dir).Scan(&got)
		if err != nil || got != ok {
			t.Fatalf("remote_dir %q: accepted=%t err=%v, want %t", dir, got, err, ok)
		}
	}
	undo0045(t, pool) // its triggers watch columns this one drops
	if _, err := pool.ExecContext(ctx, string(down)); err != nil {
		t.Fatalf("down 0029: %v", err)
	}
	check("after down", false)
	if _, err := pool.ExecContext(ctx, string(up)); err != nil {
		t.Fatalf("up 0029 again: %v", err)
	}
	check("after up", true)
	if _, err := pool.ExecContext(ctx, string(up)); err != nil {
		t.Fatalf("up 0029 must be re-runnable: %v", err)
	}
}
