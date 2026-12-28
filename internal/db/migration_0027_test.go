package db_test

import (
	"context"
	"os"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// TestMigration0027RoundTrip locks the 0027 down→up round trip: the down
// removes exactly the seed-from-Drive columns (and the reconciler's index),
// and the up restores them, CHECKs included.
func TestMigration0027RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	down, err := os.ReadFile("migrations/0027_seed_from_drive.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile("migrations/0027_seed_from_drive.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	cols := [][2]string{
		{"downloads", "keep_seeding"},
		{"publication_drive_destinations", "seed_path"},
		{"publication_intents", "seed_requested"},
		{"publication_intents", "seed_download_id"},
		{"publication_intents", "seed_error"},
	}
	check := func(stage string, want bool) {
		t.Helper()
		for _, c := range cols {
			var present bool
			if err := pool.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
			 WHERE table_schema = current_schema() AND table_name = $1 AND column_name = $2)`, c[0], c[1]).Scan(&present); err != nil {
				t.Fatal(err)
			}
			if present != want {
				t.Fatalf("%s: %s.%s present=%t, want %t", stage, c[0], c[1], present, want)
			}
		}
		var idx bool
		if err := pool.QueryRowContext(ctx, `SELECT to_regclass('idx_publication_intents_seed') IS NOT NULL`).Scan(&idx); err != nil {
			t.Fatal(err)
		}
		if idx != want {
			t.Fatalf("%s: index present=%t, want %t", stage, idx, want)
		}
	}
	check("after migrate", true)
	// The 0047 selection trigger watches downloads.keep_seeding.
	goalsDown, err := os.ReadFile("migrations/0047_seed_goals.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.ExecContext(ctx, string(goalsDown)); err != nil {
		t.Fatalf("down 0047: %v", err)
	}
	undo0045(t, pool) // its triggers watch columns this one drops
	if _, err := pool.ExecContext(ctx, string(down)); err != nil {
		t.Fatalf("down 0027: %v", err)
	}
	check("after down", false)
	if _, err := pool.ExecContext(ctx, string(up)); err != nil {
		t.Fatalf("up 0027 again: %v", err)
	}
	check("after up", true)
	if _, err := pool.ExecContext(ctx, string(up)); err != nil {
		t.Fatalf("up 0027 must be re-runnable: %v", err)
	}
}

// The seed_path CHECK accepts an empty string or an absolute path only.
func TestMigration0027SeedPathCheck(t *testing.T) {
	pool := dbtest.NewDB(t)
	ctx := context.Background()
	ins := `INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id, seed_path) VALUES ($1, 'lib', 'folder', $2)`
	for i, ok := range map[string]bool{"": true, "/mnt/gdrive/jackui": true, "relative/dir": false, "./x": false} {
		_, err := pool.ExecContext(ctx, ins, "acct-"+i, i)
		if (err == nil) != ok {
			t.Fatalf("seed_path %q: err=%v, want ok=%t", i, err, ok)
		}
	}
}
