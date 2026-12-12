package watchfolder

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"log/slog"
	"time"
)

const (
	qTryLock = `SELECT pg_try_advisory_lock(hashtext('jackui.watchfolder'))`
	qUnlock  = `SELECT pg_advisory_unlock(hashtext('jackui.watchfolder'))`
)

// Locker serializes scans across processes.
type Locker interface {
	TryLock(ctx context.Context) (release func(), ok bool, err error)
}

// PGLock is a PostgreSQL session advisory lock held on a dedicated
// connection for one scan: two primaries overlapping during a rollout never
// scan at once. A process that dies frees it with its connection.
type PGLock struct{ db *sql.DB }

// NewPGLock wraps the shared pool.
func NewPGLock(db *sql.DB) *PGLock { return &PGLock{db: db} }

// TryLock takes the lock without waiting.
func (l *PGLock) TryLock(ctx context.Context) (func(), bool, error) {
	conn, err := l.db.Conn(ctx)
	if err != nil {
		return nil, false, err
	}
	var ok bool
	if err := conn.QueryRowContext(ctx, qTryLock).Scan(&ok); err != nil || !ok {
		_ = conn.Close()
		return nil, false, err
	}
	return func() {
		uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.ExecContext(uctx, qUnlock); err != nil {
			slog.Warn("watchfolder: release the scan lock", "err", err)
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		_ = conn.Close()
	}, true, nil
}
