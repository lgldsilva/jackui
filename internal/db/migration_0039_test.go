package db_test

import (
	"os"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func TestMigration0039RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	run := func(direction string) {
		t.Helper()
		raw, err := os.ReadFile("migrations/0039_publication_progress." + direction + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.ExecContext(t.Context(), string(raw)); err != nil {
			t.Fatal(direction, err)
		}
	}
	for _, direction := range []string{"down", "down", "up", "up"} {
		run(direction)
	}
	if _, err := pool.ExecContext(t.Context(), `INSERT INTO publication_progress (intent_id, node_id, bytes) VALUES ('i', 'n', -1)`); err == nil {
		t.Fatal("negative bytes must be refused")
	}
}
