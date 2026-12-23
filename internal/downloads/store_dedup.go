package downloads

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// CreateLinked records a COMPLETED download that points at a PRE-EXISTING file
// (a library file, a cloud mount, another download's file) rather than at bytes
// this row fetched — cross-torrent dedup (#23) adopting an already-present file
// instead of re-downloading it. The row is marked linked=1. Idempotent on the
// (user, info_hash, file_index) key: an existing row is converted to the
// linked/completed state instead of duplicated.
func (s *Store) CreateLinked(ctx context.Context, d Download, externalPath string, fileSize int64) (*Download, error) {
	return s.linkIf(ctx, d, externalPath, fileSize, func() error { return nil })
}

// linkIf is CreateLinked, given up when still fails. It is asked while no removal
// can take the file away.
func (s *Store) linkIf(ctx context.Context, d Download, externalPath string, fileSize int64, still func() error) (*Download, error) {
	if d.InfoHash == "" || externalPath == "" {
		return nil, errors.New("infoHash and externalPath are required")
	}
	if d.FileIndex < 0 {
		return nil, fmt.Errorf("linked download requires a concrete file_index (>=0), got %d", d.FileIndex)
	}
	d.InfoHash = strings.ToLower(d.InfoHash)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := errors.Join(lockQueue(ctx, tx, d.UserID), useFiles(ctx, tx), still()); err != nil {
		return nil, err
	}
	id, err := s.linkRow(ctx, tx, d, externalPath, fileSize)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.limitsChanged(d.InfoHash)
	return s.Get(ctx, d.UserID, id)
}

func (s *Store) linkRow(ctx context.Context, x execer, d Download, externalPath string, fileSize int64) (id int, err error) {
	if existing, _ := s.getByKeyWith(ctx, x, d.UserID, d.InfoHash, d.FileIndex); existing != nil {
		_, err := x.ExecContext(ctx, `
			UPDATE downloads SET status=?, file_path=?, file_size=?, bytes_downloaded=?,
				linked=1, error='', completed_at=CURRENT_TIMESTAMP
			WHERE id=?`, StatusCompleted, externalPath, fileSize, fileSize, existing.ID)
		return existing.ID, err
	}
	// PG driver has no LastInsertId → RETURNING id (mirrors insertRow).
	err = x.QueryRowContext(ctx, `
		INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet,
			tracker, category, status, priority, bytes_downloaded, linked, completed_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, CURRENT_TIMESTAMP) RETURNING id`,
		d.UserID, d.InfoHash, d.FileIndex, externalPath, fileSize, d.Name, d.Magnet,
		d.Tracker, d.Category, StatusCompleted, PriorityNormal, fileSize).Scan(&id)
	return id, err
}

// CompletedBySize returns the user's completed single-file downloads whose
// file_size equals size — the candidate set cross-torrent dedup (#23) checks a
// new file against before downloading. Whole-torrent rows (file_index < 0) and
// unfinished rows are excluded.
func (s *Store) CompletedBySize(ctx context.Context, userID int, size int64) ([]Download, error) {
	if s == nil || size <= 0 {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, dlSelect+"WHERE user_id=? AND status=? AND file_path != '' AND file_index >= 0 AND file_size=?",
		userID, StatusCompleted, size)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSlice(rows)
}

// RefCountPath returns how many completed+linked downloads currently reference
// a given external file path. Used to decide whether it is safe to garbage-
// collect a file that no torrent relies on.
func (s *Store) RefCountPath(ctx context.Context, path string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM downloads WHERE file_path=? AND linked=1 AND status=?",
		path, StatusCompleted).Scan(&n)
	return n, err
}
