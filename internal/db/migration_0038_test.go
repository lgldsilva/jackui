package db_test

import (
	"os"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func TestMigration0038RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	run := func(direction string) error {
		raw, err := os.ReadFile("migrations/0038_resource_permissions." + direction + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		_, err = pool.ExecContext(t.Context(), string(raw))
		return err
	}
	if _, err := pool.ExecContext(t.Context(), `UPDATE access_policy SET active=true`); err != nil {
		t.Fatal(err)
	}
	if err := run("down"); err == nil {
		t.Fatal("active restrictions must block rollback")
	}
	if _, err := pool.ExecContext(t.Context(), `UPDATE access_policy SET active=false`); err != nil {
		t.Fatal(err)
	}
	for _, direction := range []string{"down", "down", "up", "up"} {
		if err := run(direction); err != nil {
			t.Fatal(direction, err)
		}
	}
}
