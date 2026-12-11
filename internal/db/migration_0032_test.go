package db_test

import (
	"context"
	"os"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// TestMigration0032RoundTrip locks the 0032 down→up round trip of the
// per-owner listing index.
func TestMigration0032RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	ctx := context.Background()
	hasIndex := func() bool {
		var ok bool
		if err := pool.QueryRowContext(ctx, `SELECT to_regclass('idx_publication_intents_owner_created') IS NOT NULL`).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !hasIndex() {
		t.Fatal("index missing after migrate")
	}
	for i, f := range []string{"migrations/0032_publication_intents_owner_index.down.sql", "migrations/0032_publication_intents_owner_index.up.sql"} {
		sqlText, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.ExecContext(ctx, string(sqlText)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if got, want := hasIndex(), i == 1; got != want {
			t.Fatalf("after %s index present = %v, want %v", f, got, want)
		}
	}
}
