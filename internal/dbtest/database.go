package dbtest

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"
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

const databasePrefix = "dbtest_p"

func processDatabase(t *testing.T, base string) string {
	t.Helper()
	dbOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		name := fmt.Sprintf("%s%d_%d", databasePrefix, os.Getpid(), time.Now().UnixNano())
		var url string
		if url, dbErr = withDatabase(base, name); dbErr != nil {
			return
		}
		if alive, dbErr = createDatabase(ctx, base, name); dbErr == nil {
			sharedURL, ownedURL = base, url
			// Tests that build a DSN themselves, some for child processes, follow.
			dbErr = os.Setenv(envURL, ownedURL)
		}
	})
	if dbErr != nil {
		t.Fatalf("test database (the role needs CREATEDB): %v", dbErr)
	}
	return ownedURL
}

// createDatabase makes the database and returns a connection that holds a lock
// named after it. PostgreSQL drops the lock with the process, however it ends, so
// a database whose lock is free has no owner: those are removed here first.
func createDatabase(ctx context.Context, base, name string) (*sql.Conn, error) {
	admin, err := sql.Open("pgx", base)
	if err != nil {
		return nil, err
	}
	conn, err := admin.Conn(ctx)
	if err != nil {
		_ = admin.Close()
		return nil, err
	}
	if err := func() error {
		if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, advisoryKey); err != nil {
			return err
		}
		defer func() { _, _ = conn.ExecContext(ctx, `SELECT pg_advisory_unlock($1)`, advisoryKey) }()
		if err := dropAbandoned(ctx, conn); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock(hashtextextended($1, 0))`, name); err != nil {
			return err
		}
		_, err := conn.ExecContext(ctx, fmt.Sprintf("CREATE DATABASE %q", name))
		return err
	}(); err != nil {
		_ = conn.Close()
		_ = admin.Close()
		return nil, err
	}
	return conn, nil
}

func dropAbandoned(ctx context.Context, conn *sql.Conn) error {
	rows, err := conn.QueryContext(ctx, `SELECT datname FROM pg_database WHERE datname ~ ('^' || $1 || '[0-9]+_[0-9]+$')`, databasePrefix)
	if err != nil {
		return err
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			_ = rows.Close()
			return err
		}
		names = append(names, n)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, n := range names {
		var free bool
		if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, 0))`, n).Scan(&free); err != nil {
			return err
		}
		if !free {
			continue
		}
		// A child of the dead process may linger: it is then left for the next run.
		_, _ = conn.ExecContext(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %q", n))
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
	u.Path = "/" + name
	return u.String(), nil
}
