package dbtest

import (
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"
)

func openPool(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	pool, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	return pool
}

// The application's global locks must not reach across test processes.
func TestAdvisoryLocksDoNotReachOtherProcesses(t *testing.T) {
	mine, isolated := NewDB(t), NewIsolatedDB(t)
	other, err := openPool(t, sharedURL).Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	// Any key does; one per process keeps two runs of this test apart.
	lock := fmt.Sprintf(`SELECT pg_try_advisory_lock(4242, %d)`, os.Getpid())
	var got bool
	if err := other.QueryRowContext(t.Context(), lock).Scan(&got); err != nil || !got {
		t.Fatalf("other process: %v, %v", got, err)
	}
	for name, pool := range map[string]*sql.DB{"NewDB": mine, "NewIsolatedDB": isolated} {
		conn, err := pool.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.QueryRowContext(t.Context(), lock).Scan(&got); err != nil || !got {
			t.Errorf("%s is blocked by another process: %v", name, err)
		}
		_, _ = conn.ExecContext(t.Context(), `SELECT pg_advisory_unlock_all()`)
		_ = conn.Close()
	}
	if os.Getenv(envURL) != ownedURL {
		t.Error("a test that reads the environment would use the shared database")
	}
}

func TestAbandonedDatabasesAreRemoved(t *testing.T) {
	NewDB(t)
	shared := openPool(t, sharedURL)
	exists := func(name string) (n int) {
		t.Helper()
		if err := shared.QueryRow(`SELECT count(*) FROM pg_database WHERE datname = $1`, name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	stamp := time.Now().Format("150405")
	first, second := databasePrefix+"1_"+stamp, databasePrefix+"2_"+stamp
	owner, err := createDatabase(t.Context(), sharedURL, first)
	if err != nil {
		t.Fatal(err)
	}
	next, err := createDatabase(t.Context(), sharedURL, second)
	if err != nil {
		t.Fatal(err)
	}
	if exists(first) != 1 {
		t.Fatal("removed a database in use")
	}
	for _, c := range []*sql.Conn{owner, next} { // the processes end
		_, _ = c.ExecContext(t.Context(), `SELECT pg_advisory_unlock_all()`)
		_ = c.Close()
	}
	conn, err := shared.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if err := dropAbandoned(t.Context(), conn); err != nil {
		t.Fatal(err)
	}
	if exists(first)+exists(second) != 0 {
		t.Fatal("left abandoned databases behind")
	}
	var mine string
	if err := NewDB(t).QueryRow(`SELECT current_database()`).Scan(&mine); err != nil || exists(mine) != 1 {
		t.Fatalf("removed this process's own database: %v", err)
	}
}
