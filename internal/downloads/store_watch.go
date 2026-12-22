package downloads

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

// AfterEnqueue runs inside EnqueueWatched's transaction, right after the row
// is inserted: the caller records its own bookkeeping (the watch-folder
// ledger) atomically with the row. An error rolls both back.
type AfterEnqueue func(ctx context.Context, tx *dbutil.Tx, row *Download) error

// WatchOptions are a watched row's start flags: Paused adds it paused;
// SeedAfter keeps it seeding once completed (Download.SeedAfter).
type WatchOptions struct {
	Paused, SeedAfter bool
}

// EnqueueWatched enqueues a WHOLE torrent (FileIndexWholeTorrent) for the
// watch folder. Unlike Create it never touches an existing row: when the
// owner already has ANY row of that torrent (whole or per-file, any status,
// archived included) it returns that row with inserted=false and changes
// nothing, so a dropped file can neither requeue, unpause nor overlap the
// owner's own downloads. A fresh row starts queued, or paused when asked.
// A unique violation from a concurrent insert is reported the same way.
func (s *Store) EnqueueWatched(ctx context.Context, d Download, opt WatchOptions, after AfterEnqueue) (row *Download, inserted bool, err error) {
	if d.InfoHash == "" || d.Magnet == "" || d.UserID == 0 {
		return nil, false, errors.New("userID, infoHash and magnet are required")
	}
	d.InfoHash = strings.ToLower(d.InfoHash)
	if existing, err := s.anyRowOf(ctx, s.db, d.UserID, d.InfoHash); err != nil || existing != nil {
		return existing, false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()
	// Re-check inside the transaction: narrows the window in which a UI
	// download of the same torrent could slip in between (accepted: no lock
	// is shared with the UI create path).
	if existing, err := s.anyRowOf(ctx, tx, d.UserID, d.InfoHash); err != nil || existing != nil {
		return existing, false, err
	}
	row, err = s.insertWatched(ctx, tx, d, opt)
	if isUniqueViolation(err) {
		_ = tx.Rollback()
		existing, gerr := s.anyRowOf(ctx, s.db, d.UserID, d.InfoHash)
		return existing, false, gerr
	}
	if err != nil {
		return nil, false, err
	}
	if after != nil {
		if err := after(ctx, tx, row); err != nil {
			return nil, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return row, true, nil
}

func (s *Store) insertWatched(ctx context.Context, tx *dbutil.Tx, d Download, opt WatchOptions) (*Download, error) {
	status := StatusQueued
	if opt.Paused {
		status = StatusPaused
	}
	var id int64
	err := tx.QueryRowContext(ctx, `
		INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet, tracker, category, status, priority, source, dest_base, dest_subdir, queued_since, seed_after)
		VALUES(?, ?, ?, '', 0, ?, ?, '', ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP, ?) RETURNING id
	`, d.UserID, d.InfoHash, FileIndexWholeTorrent, d.Name, d.Magnet, d.Category, status, PriorityNormal, d.Source, d.DestBase, d.DestSubdir, opt.SeedAfter).Scan(&id)
	if err != nil {
		return nil, err
	}
	return s.getWith(ctx, tx, d.UserID, int(id))
}

// anyRowOf returns the owner's oldest row of the torrent, or nil.
func (s *Store) anyRowOf(ctx context.Context, x execer, userID int, infoHash string) (*Download, error) {
	lower, upper := hashSpellings(infoHash)
	row, err := scanRow(x.QueryRowContext(ctx, dlSelect+"WHERE user_id=? AND info_hash IN (?, ?) ORDER BY id LIMIT 1", userID, lower, upper))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return row, err
}

// isUniqueViolation reports a PostgreSQL unique_violation (SQLSTATE 23505)
// without importing a driver.
func isUniqueViolation(err error) bool {
	var coded interface{ SQLState() string }
	return errors.As(err, &coded) && coded.SQLState() == "23505"
}
