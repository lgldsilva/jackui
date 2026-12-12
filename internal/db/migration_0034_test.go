package db_test

import (
	"context"
	"os"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// TestMigration0034RoundTrip locks the 0034 down→up round trip of the watch
// folder ledger and its key constraints.
func TestMigration0034RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	ctx := context.Background()
	has := func() bool {
		var ok bool
		if err := pool.QueryRowContext(ctx, `SELECT to_regclass('watch_folder_items') IS NOT NULL`).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	for i, f := range []string{"migrations/0034_watch_folder_ledger.down.sql", "migrations/0034_watch_folder_ledger.up.sql"} {
		sqlText, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.ExecContext(ctx, string(sqlText)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if got, want := has(), i == 1; got != want {
			t.Fatalf("after %s table present = %v, want %v", f, got, want)
		}
	}
	const ins = `INSERT INTO watch_folder_items(info_hash, destination, alias, claim_token, processing_path, file_name, state, owner_id)
	 VALUES($1, 'local:/b', 'homelab', $2, 'p', 'f.torrent', $3, 1)`
	hash := "0123456789abcdef0123456789abcdef01234567"
	if _, err := pool.ExecContext(ctx, ins, hash, "00000000000000aa", "claimed"); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]any{
		"duplicate destination": {hash, "00000000000000bb", "claimed"},
		"bad state":             {"1123456789abcdef0123456789abcdef01234567", "00000000000000cc", "weird"},
		"bad hash":              {"XYZ", "00000000000000dd", "claimed"},
		"bad token":             {"2123456789abcdef0123456789abcdef01234567", "nothex", "claimed"},
	} {
		if _, err := pool.ExecContext(ctx, ins, args...); err == nil {
			t.Errorf("%s: insert must be refused", name)
		}
	}
}
