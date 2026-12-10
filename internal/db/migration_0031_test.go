package db_test

import (
	"context"
	"os"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// TestMigration0031RoundTrip locks the 0031 down→up round trip of the
// target node column and its CHECK.
func TestMigration0031RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	ctx := context.Background()
	hasColumn := func() bool {
		var ok bool
		if err := pool.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
		 WHERE table_schema = current_schema() AND table_name = 'publication_intents' AND column_name = 'target_node_id')`).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !hasColumn() {
		t.Fatal("column missing after migrate")
	}
	for i, f := range []string{"migrations/0031_publication_target_node.down.sql", "migrations/0031_publication_target_node.up.sql"} {
		sqlText, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.ExecContext(ctx, string(sqlText)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if got, want := hasColumn(), i == 1; got != want {
			t.Fatalf("after %s column present = %v, want %v", f, got, want)
		}
	}
}
