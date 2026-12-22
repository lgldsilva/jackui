package db_test

import (
	"os"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func TestMigration0043RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	exec := func(query string) {
		t.Helper()
		if _, err := pool.ExecContext(t.Context(), query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	for _, direction := range []string{"down", "down", "up", "up"} {
		raw, err := os.ReadFile("migrations/0043_torrent_prefs." + direction + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		exec(string(raw))
		var indexed bool
		if err := pool.QueryRowContext(t.Context(), `SELECT to_regclass('idx_dl_lower_hash') IS NOT NULL`).Scan(&indexed); err != nil || indexed != (direction == "up") {
			t.Fatalf("after %s: index present = %t, %v", direction, indexed, err)
		}
	}
	dbtest.SeedUsers(t, pool, 1)
	exec(`INSERT INTO torrent_prefs (user_id, info_hash, down_limit) VALUES (1, 'ab', 0)`)
	for name, query := range map[string]string{
		"a negative limit":   `INSERT INTO torrent_prefs (user_id, info_hash, up_limit) VALUES (1, 'cd', -1)`,
		"an upper-case hash": `INSERT INTO torrent_prefs (user_id, info_hash) VALUES (1, 'AB')`,
		"a second row":       `INSERT INTO torrent_prefs (user_id, info_hash) VALUES (1, 'ab')`,
	} {
		if _, err := pool.ExecContext(t.Context(), query); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
	// An older release keeps writing hashes in any case, both of one torrent too.
	exec(`INSERT INTO downloads (user_id, info_hash, file_index, file_path, file_size, name, magnet, tracker, category, status) VALUES (1, 'AB', 0, '', 0, 'n', 'm', '', '', 'queued'), (1, 'ab', 0, '', 0, 'n', 'm', '', '', 'queued')`)
	exec(`DELETE FROM users WHERE id = 1`)
	var left int
	if err := pool.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM torrent_prefs`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d rows outlive their user, %v", left, err)
	}
}
