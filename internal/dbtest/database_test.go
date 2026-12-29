package dbtest

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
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
	if os.Getenv(envURL) != ownedURL || URL(t) != ownedURL {
		t.Error("a test that reads the environment would use the shared database")
	}
}

func databaseExists(t *testing.T, name string) bool {
	t.Helper()
	var n int
	if err := openPool(t, sharedURL).QueryRow(`SELECT count(*) FROM pg_database WHERE datname = $1`, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

func newDatabase(t *testing.T, base string) (*sql.Conn, string) {
	t.Helper()
	conn, name, err := createDatabase(t.Context(), base)
	if err != nil {
		t.Fatal(err)
	}
	return conn, name
}

// endProcess lets go of what a process holds, as its end would.
func endProcess(conn *sql.Conn) {
	_, _ = conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock_all()`)
	_ = conn.Close()
}

func cleanUp(t *testing.T, base string) {
	t.Helper()
	conn, err := openPool(t, base).Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if err := withSetupLock(t.Context(), conn, func() error {
		prefix, err := databasePrefix(t.Context(), conn)
		if err != nil {
			return err
		}
		return dropAbandoned(t.Context(), conn, prefix)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAbandonedDatabasesAreRemoved(t *testing.T) {
	mine := NewDB(t)
	owner, first := newDatabase(t, sharedURL)
	next, second := newDatabase(t, sharedURL)
	if !databaseExists(t, first) {
		t.Fatal("removed a database in use")
	}
	endProcess(owner)
	endProcess(next)
	cleanUp(t, sharedURL)
	if databaseExists(t, first) || databaseExists(t, second) {
		t.Fatal("left abandoned databases behind")
	}
	var name string
	if err := mine.QueryRow(`SELECT current_database()`).Scan(&name); err != nil || !databaseExists(t, name) {
		t.Fatalf("removed this process's own database: %v", err)
	}
}

// Two worktrees may name different databases of one server. A run from one must
// not remove what a run from the other is using.
func TestRunsFromAnotherDatabaseAreLeftAlone(t *testing.T) {
	NewDB(t)
	owner, name := newDatabase(t, sharedURL)
	defer endProcess(owner)
	base, baseName := newDatabase(t, sharedURL) // stands for the other worktree's
	defer endProcess(base)
	other, err := withDatabase(sharedURL, baseName)
	if err != nil {
		t.Fatal(err)
	}
	from, theirs := newDatabase(t, other)
	cleanUp(t, sharedURL)
	if !databaseExists(t, name) || !databaseExists(t, theirs) {
		t.Fatal("removed a database another run is using")
	}
	endProcess(from)
	cleanUp(t, other)
	if databaseExists(t, theirs) {
		t.Fatal("left an abandoned database behind")
	}
}

func TestDatabaseDDLRefusesOtherNames(t *testing.T) {
	for _, name := range []string{"", "jackui", "dbtest_1_p2", `dbtest_1_p2_3"; DROP DATABASE jackui; --`} {
		if err := databaseDDL(t.Context(), nil, "DROP DATABASE", name); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
}

// Whatever fails, the caller must hear of it and get no half-made database.
func TestDatabaseSetupReportsFailures(t *testing.T) {
	NewDB(t)
	for name, base := range map[string]string{
		"nobody listens": "postgres://jackui@127.0.0.1:1/jackui_test?connect_timeout=2",
		"not a DSN":      "postgres://jackui@127.0.0.1:port/x",
	} {
		if conn, db, err := createDatabase(t.Context(), base); err == nil || conn != nil || db != "" {
			t.Errorf("%s: %v, %q, %v", name, conn, db, err)
		}
	}
	if _, err := withDatabase("postgres://%zz", "x"); err == nil {
		t.Error("accepted a broken URL")
	}
	conn, err := openPool(t, sharedURL).Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ran := false
	_ = conn.Close()
	if err := withSetupLock(t.Context(), conn, func() error { ran = true; return nil }); err == nil || ran {
		t.Errorf("went on without the lock: %v", err)
	}
	if _, err := databasePrefix(t.Context(), conn); err == nil {
		t.Error("made up a prefix")
	}
	if err := dropAbandoned(t.Context(), conn, "dbtest_0_p"); err == nil {
		t.Error("cleaned up without a connection")
	}
}

// A role that may not create databases is the likely mistake: say so, keep nothing.
func TestRoleWithoutCreateDB(t *testing.T) {
	NewDB(t)
	shared := openPool(t, sharedURL)
	role := fmt.Sprintf("dbtest_role_%d", os.Getpid())
	if _, err := shared.Exec(fmt.Sprintf("CREATE ROLE %q LOGIN PASSWORD 'x'", role)); err != nil {
		t.Skipf("this role cannot create others: %v", err)
	}
	t.Cleanup(func() { _, _ = shared.Exec(fmt.Sprintf("DROP ROLE %q", role)) })
	u, err := url.Parse(sharedURL)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(role, "x")
	if conn, name, err := createDatabase(t.Context(), u.String()); err == nil || conn != nil || name != "" {
		t.Fatalf("got %v, %q, %v", conn, name, err)
	}
}

func TestOwnedDatabaseAliases(t *testing.T) {
	for _, key := range []string{"dbname", "database", "%64bname"} {
		dsn, err := withDatabase("postgres://localhost/shared?sslmode=disable&"+key+"=shared", "owned")
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := pgx.ParseConfig(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Database != "owned" || cfg.TLSConfig != nil {
			t.Errorf("%s: database %q, want owned with sslmode preserved", key, cfg.Database)
		}
	}
}
