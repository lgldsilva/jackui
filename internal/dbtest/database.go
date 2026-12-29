package dbtest

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Every test process works in a database of its own. Advisory locks span a whole
// database, whatever the schema: with a shared one, a package that held the
// application's global locks made unrelated tests of another time out.
var (
	dbOnce    sync.Once
	dbErr     error
	sharedURL string    // what the environment named
	ownedURL  string    // this process's database
	alive     *sql.Conn // open until the process ends, see createDatabase
)

// URL returns the DSN of this process's own database, for tests that open and
// migrate it themselves. Skips like NewDB.
func URL(t *testing.T) string {
	t.Helper()
	return processDatabase(t, requireURL(t, os.Getenv(envURL), os.Getenv("CI") == "true"))
}

func processDatabase(t *testing.T, base string) string {
	t.Helper()
	dbOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		var name string
		if alive, name, dbErr = createDatabase(ctx, base); dbErr != nil {
			return
		}
		if ownedURL, dbErr = withDatabase(base, name); dbErr == nil {
			sharedURL = base
			// Tests that build a DSN themselves, some for child processes, follow.
			dbErr = os.Setenv(envURL, ownedURL)
		}
	})
	if dbErr != nil {
		t.Fatalf("test database (the role needs CREATEDB): %v", dbErr)
	}
	return ownedURL
}

// createDatabase makes a database and returns its name and a connection that
// holds a lock named after it. PostgreSQL drops the lock with the process, however
// it ends, so a database whose lock is free has no owner: those are removed first.
func createDatabase(ctx context.Context, base string) (*sql.Conn, string, error) {
	admin, err := sql.Open("pgx", base)
	if err != nil {
		return nil, "", err
	}
	admin.SetMaxIdleConns(0) // closing conn must end the session, and free the lock
	conn, err := admin.Conn(ctx)
	if err != nil {
		_ = admin.Close()
		return nil, "", err
	}
	var name string
	if err := withSetupLock(ctx, conn, func() error {
		prefix, err := databasePrefix(ctx, conn)
		if err != nil {
			return err
		}
		if err := dropAbandoned(ctx, conn, prefix); err != nil {
			return err
		}
		name = fmt.Sprintf("%s%d_%d", prefix, os.Getpid(), time.Now().UnixNano())
		if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock(hashtextextended($1, 0))`, name); err != nil {
			return err
		}
		return databaseDDL(ctx, conn, "CREATE DATABASE", name)
	}); err != nil {
		_ = conn.Close()
		_ = admin.Close()
		return nil, "", err
	}
	return conn, name, nil
}

var databaseName = regexp.MustCompile(`^dbtest_[0-9]+_p[0-9]+_[0-9]+$`)

// databaseDDL runs verb on one of this package's databases. An identifier cannot
// be a query parameter, so only names of their exact form get into the statement.
func databaseDDL(ctx context.Context, conn *sql.Conn, verb, name string) error {
	if !databaseName.MatchString(name) {
		return fmt.Errorf("not a test database: %q", name)
	}
	_, err := conn.ExecContext(ctx, fmt.Sprintf("%s %q", verb, name)) // NOSONAR go:S2077 -- verb is a constant, name passed the allowlist above
	return err
}

// withSetupLock runs fn while no other process creates or removes databases.
func withSetupLock(ctx context.Context, conn *sql.Conn, fn func() error) error {
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, advisoryKey); err != nil {
		return err
	}
	defer func() { _, _ = conn.ExecContext(ctx, `SELECT pg_advisory_unlock($1)`, advisoryKey) }()
	return fn()
}

// databasePrefix starts the names of the databases made from the one conn is in.
// Locks do not reach another database, but every database is listed: without the
// origin in the name, runs from two of them would take each other's for abandoned.
func databasePrefix(ctx context.Context, conn *sql.Conn) (prefix string, err error) {
	err = conn.QueryRowContext(ctx, `SELECT 'dbtest_' || oid || '_p' FROM pg_database WHERE datname = current_database()`).Scan(&prefix)
	return prefix, err
}

func dropAbandoned(ctx context.Context, conn *sql.Conn, prefix string) error {
	var names string
	if err := conn.QueryRowContext(ctx, `SELECT coalesce(string_agg(datname, ' '), '') FROM pg_database
		WHERE datname ~ ('^' || $1 || '[0-9]+_[0-9]+$')`, prefix).Scan(&names); err != nil {
		return err
	}
	for _, n := range strings.Fields(names) {
		var free bool
		if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, 0))`, n).Scan(&free); err != nil {
			return err
		}
		if !free {
			continue
		}
		// A child of the dead process may linger: it is then left for the next run.
		_ = databaseDDL(ctx, conn, "DROP DATABASE IF EXISTS", n)
		if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, n); err != nil {
			return err
		}
	}
	return nil
}

func withDatabase(base, name string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	// pgx applies both spellings after the path. Never migrate a database
	// selected by a query parameter of the shared URL.
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return "", err
	}
	q.Del("dbname")
	q.Del("database")
	u.RawQuery = q.Encode()
	u.Path = "/" + name
	dsn := u.String()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.Database != name {
		return "", fmt.Errorf("test database selection failed")
	}
	return dsn, nil
}
