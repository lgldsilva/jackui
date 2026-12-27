package downloads

import (
	"context"
	"database/sql"
)

// StartMove flips a row to `moving`; false when it was deleted meanwhile, so
// the caller dispatches no move for it.
func (s *Store) StartMove(ctx context.Context, userID, id int) (bool, error) {
	return changedRow(s.db.ExecContext(ctx,
		`UPDATE downloads SET status=? WHERE id=? AND user_id=?`, StatusMoving, id, userID))
}

// FinishMove is SetStatus(completed) that also reports whether the row still
// existed: a row deleted during its move must not be announced or re-seeded.
func (s *Store) FinishMove(ctx context.Context, userID, id int) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	ok, err := changedRow(tx.ExecContext(ctx, `UPDATE downloads SET status=?,completed_at=CURRENT_TIMESTAMP,seed_stopped_at=NULL WHERE id=? AND user_id=?`, StatusCompleted, id, userID))
	if err != nil || !ok {
		return false, err
	}
	if err := changedGoals(ctx, tx, []int{id}); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func changedRow(res sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ExistingIDs returns the subset of ids that still have a row, whatever its
// owner or status.
func (s *Store) ExistingIDs(ctx context.Context, ids []int) (map[int]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM downloads WHERE id = ANY(?)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	present := make(map[int]bool, len(ids))
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		present[id] = true
	}
	return present, rows.Err()
}

const sqlTorrentNeeded = `SELECT EXISTS (SELECT 1 FROM downloads
		WHERE info_hash IN (?, ?) AND id <> ? AND archived_at IS NULL
		  AND (status IN (?, ?, ?) OR ((? OR keep_seeding) AND status = ? AND seed_stopped_at IS NULL)))`

// TorrentNeeded reports whether a row other than exceptID (any owner) still
// needs torrent infoHash loaded: one wanting its data or, when completedSeeds,
// a finished one that was not seed-stopped. A seed from Drive always counts: its
// pin may be gone already, cleared by the delete itself. Unlike OtherLiveRow, a
// finished download of a torrent nobody seeds does not count.
func (s *Store) TorrentNeeded(ctx context.Context, infoHash string, exceptID int, completedSeeds bool) (bool, error) {
	var found bool
	lower, upper := hashSpellings(infoHash)
	err := s.db.QueryRowContext(ctx, sqlTorrentNeeded, lower, upper, exceptID, StatusQueued, StatusDownloading, StatusMoving, completedSeeds, StatusCompleted).Scan(&found)
	return found, err
}
