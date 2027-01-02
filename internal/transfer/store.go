package transfer

import (
	"context"
	"database/sql"
	"log"
	"time"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

// Pending is a transfer (move/promote) whose copy must survive a restart. The
// intent is persisted BEFORE the copy starts and removed when it completes, so a
// boot reconciler can re-submit whatever was interrupted by a deploy/crash. The
// copy itself is resume-aware (copyFileAndRemove skips files already at the
// destination), so a re-submit only finishes what's left — it never re-copies
// what a previous run already moved.
type Pending struct {
	ID      int64
	Kind    string // "promote" | "local-move" | "local-promote"
	Src     string
	Dst     string
	Payload string // kind-specific JSON (promote: downloadID/userID/keepSeeding)
}

// Store persists pending transfers in PostgreSQL (shared pool).
// nil-safe so callers can stay agnostic to whether persistence is wired.
type Store struct {
	db *dbutil.DB
}

// OpenStore wires the pending-transfers store onto the shared Postgres pool.
// Schema is applied centrally (internal/db migrations).
func OpenStore(pool *sql.DB) (*Store, error) {
	return &Store{db: dbutil.Wrap(pool)}, nil
}

// Close is a no-op: the shared pool's lifecycle is owned by main.

// Add persists a pending transfer and returns its id (0 when the store is nil).
func (s *Store) Add(ctx context.Context, p Pending) (int64, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, dbutil.FilesUseLockSQL); err != nil {
		return 0, err
	}
	var id int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO pending_transfers (kind, src, dst, payload) VALUES (?, ?, ?, ?) RETURNING id`,
		p.Kind, p.Src, p.Dst, p.Payload,
	).Scan(&id)
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// SetPayload rewrites the payload of a pending transfer (no-op on id 0).
func (s *Store) SetPayload(ctx context.Context, id int64, payload string) error {
	if s == nil || s.db == nil || id == 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `UPDATE pending_transfers SET payload = ? WHERE id = ?`, payload, id)
	return err
}

// Remove deletes a pending transfer once its copy completed (no-op on id 0).
func (s *Store) Remove(ctx context.Context, id int64) error {
	if s == nil || s.db == nil || id == 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM pending_transfers WHERE id = ?`, id)
	return err
}

// forgetWaits separates the tries of Forget after the first.
var forgetWaits = []time.Duration{time.Second, 10 * time.Second, time.Minute, 10 * time.Minute}

// Forget is Remove for an entry that is settled: left behind, the next start would
// run a canceled move again. When the database does not answer it goes on trying
// in the background.
func (s *Store) Forget(ctx context.Context, id int64) {
	if err := s.Remove(ctx, id); err != nil {
		log.Printf("transfer: pending entry #%d not removed yet: %v", id, err)
		go s.forgetLater(id, forgetWaits)
	}
}

func (s *Store) forgetLater(id int64, waits []time.Duration) bool {
	for _, wait := range waits {
		time.Sleep(wait)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := s.Remove(ctx, id)
		cancel()
		if err == nil {
			return true
		}
	}
	log.Printf("transfer: pending entry #%d could not be removed: the next start takes it up", id)
	return false
}

// List returns every pending transfer in insertion order (oldest first).
func (s *Store) List(ctx context.Context) ([]Pending, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, kind, src, dst, payload FROM pending_transfers ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Pending
	for rows.Next() {
		var p Pending
		if err := rows.Scan(&p.ID, &p.Kind, &p.Src, &p.Dst, &p.Payload); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
