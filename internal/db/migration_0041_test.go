package db_test

import (
	"os"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func TestMigration0041RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	exec := func(query string) {
		t.Helper()
		if _, err := pool.ExecContext(t.Context(), query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	for _, direction := range []string{"down", "down", "up", "up"} {
		raw, err := os.ReadFile("migrations/0041_watchlist_backlog." + direction + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		exec(string(raw))
	}
	dbtest.SeedUsers(t, pool, 1)
	exec(`INSERT INTO watchlists (user_id, query) VALUES (1, 'q')`)
	// What a release that does not know the table does: record a hit, delete
	// the watchlist.
	exec(`INSERT INTO watchlist_seen (watchlist_id, info_hash) SELECT id, 'h' FROM watchlists`)
	exec(`INSERT INTO watchlist_backlog (watchlist_id, info_hash, query, category) SELECT id, 'h', 'q', '' FROM watchlists`)
	if _, err := pool.ExecContext(t.Context(), `INSERT INTO watchlist_backlog (watchlist_id, info_hash, query, category) SELECT id, 'unseen', 'q', '' FROM watchlists`); err == nil {
		t.Error("a release that was never recorded as a hit must be refused")
	}
	exec(`DELETE FROM watchlists`)
	var left int
	if err := pool.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM watchlist_backlog`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d rows outlive their watchlist, %v", left, err)
	}
}
