package db_test

import (
	"os"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func TestMigration0042RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	run := func(direction string) {
		t.Helper()
		raw, err := os.ReadFile("migrations/0042_torrent_totals." + direction + ".sql")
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
	hash := strings.Repeat("a", 40)
	for _, bad := range []string{
		`INSERT INTO torrent_totals (info_hash, downloaded) VALUES ('` + hash + `', -1)`,
		`INSERT INTO torrent_totals (info_hash) VALUES ('` + strings.ToUpper(hash) + `')`,
		`INSERT INTO torrent_totals (info_hash) VALUES ('')`,
	} {
		if _, err := pool.ExecContext(t.Context(), bad); err == nil {
			t.Errorf("must be refused: %s", bad)
		}
	}
}
