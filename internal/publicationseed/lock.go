package publicationseed

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"log/slog"
	"time"
)

// The reconciler's session-level advisory lock, keyed by name.
const (
	qTryLock = `SELECT pg_try_advisory_lock(hashtext($1))`
	qUnlock  = `SELECT pg_advisory_unlock(hashtext($1))`
)

// PGLock is a Locker over a PostgreSQL session advisory lock, held on a
// dedicated connection for the duration of a tick: two primaries overlapping
// during a start-first rollout never reconcile at the same time. A node that
// dies with the lock frees it with its connection.
type PGLock struct {
	db   *sql.DB
	name string
}

// NewPGLock wraps the shared pool.
func NewPGLock(db *sql.DB) *PGLock { return NamedLock(db, "jackui.publicationseed") }

func NamedLock(db *sql.DB, name string) *PGLock { return &PGLock{db: db, name: name} }

// TryLock takes the lock without waiting.
func (l *PGLock) TryLock(ctx context.Context) (func(), bool, error) {
	conn, err := l.db.Conn(ctx)
	if err != nil {
		return nil, false, err
	}
	var ok bool
	if err := conn.QueryRowContext(ctx, qTryLock, l.name).Scan(&ok); err != nil || !ok {
		_ = conn.Close()
		return nil, false, err
	}
	release := func() {
		// Unlock even when the tick's ctx is done; a failed unlock closes
		// the connection, which frees the lock too.
		uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.ExecContext(uctx, qUnlock, l.name); err != nil {
			slog.Warn("publicationseed: release the reconcile lock", "err", err)
			// Discard the connection (it may still hold the lock).
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		_ = conn.Close()
	}
	return release, true, nil
}
