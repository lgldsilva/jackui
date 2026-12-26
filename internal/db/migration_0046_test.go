package db_test

import (
	"os"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func TestMigration0046RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	run := func(direction string) {
		t.Helper()
		raw, err := os.ReadFile("migrations/0046_cast_devices." + direction + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.ExecContext(t.Context(), string(raw)); err != nil {
			t.Fatalf("%s: %v", direction, err)
		}
	}
	insert := `INSERT INTO cast_devices (name, location, host, udn) VALUES ('a','l','h','u')`
	if _, err := pool.ExecContext(t.Context(), insert); err != nil {
		t.Fatal(err)
	}
	run("up") // repeatable: keeps what is there
	var n int
	if err := pool.QueryRowContext(t.Context(), `SELECT count(*) FROM cast_devices`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d rows, %v", n, err)
	}
	run("down")
	if _, err := pool.ExecContext(t.Context(), insert); err == nil {
		t.Fatal("the table survives the rollback")
	}
	run("up")
	if _, err := pool.ExecContext(t.Context(), insert); err != nil {
		t.Fatal(err)
	}
}
