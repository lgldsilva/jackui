package db_test

import (
	"context"
	"os"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// TestMigration0030RoundTrip locks the 0030 down→up round trip of the
// resume checkpoints table and its state-size check.
func TestMigration0030RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	ctx := context.Background()
	exists := func() bool {
		var ok bool
		if err := pool.QueryRowContext(ctx, `SELECT to_regclass('publication_resume_checkpoints') IS NOT NULL`).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !exists() {
		t.Fatal("table missing after migrate")
	}
	insert := `INSERT INTO publication_resume_checkpoints (info_hash, file_index, file_offset, file_length, byte_offset, sha256_state)
	 VALUES ('0123456789abcdef0123456789abcdef01234567', 0, 0, 100, 10, $1)`
	if _, err := pool.ExecContext(ctx, insert, make([]byte, 108)); err != nil {
		t.Fatalf("a 108-byte state was refused: %v", err)
	}
	if _, err := pool.ExecContext(ctx, insert, make([]byte, 107)); err == nil {
		t.Fatal("a 107-byte state was accepted")
	}
	for _, f := range []string{"migrations/0030_publication_resume_checkpoints.down.sql", "migrations/0030_publication_resume_checkpoints.up.sql"} {
		sqlText, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.ExecContext(ctx, string(sqlText)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	if !exists() {
		t.Fatal("table missing after down→up")
	}
}
