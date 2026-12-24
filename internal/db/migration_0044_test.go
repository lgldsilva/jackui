package db_test

import (
	"os"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func TestMigration0044RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	exec := func(query string) {
		t.Helper()
		if _, err := pool.ExecContext(t.Context(), query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	for _, direction := range []string{"down", "down", "up", "up"} {
		raw, err := os.ReadFile("migrations/0044_edge_libraries." + direction + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		exec(string(raw))
	}
	const insert = `INSERT INTO edge_libraries (name, library_id, path, allowed_users, restricted, user_subpath, mount_key) `
	exec(insert + `VALUES ('Drive', 'lib', '/mnt', '["ana"]', true, false, '')`)
	for name, values := range map[string]string{
		"a second row":        `VALUES ('Drive', 'lib', '/mnt', '[]', false, false, '')`,
		"an empty library id": `VALUES ('Other', '', '/mnt', '[]', false, false, '')`,
		"a missing audience":  `VALUES ('Other', 'lib', '/mnt', NULL, false, false, '')`,
	} {
		if _, err := pool.ExecContext(t.Context(), insert+values); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
}
