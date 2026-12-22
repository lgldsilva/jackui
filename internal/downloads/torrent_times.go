package downloads

import (
	"context"
	"database/sql"
	"time"
)

// TorrentTimes returns when the torrent of d was added (its first row) and when
// it completed (its last row; nil until every row is). Same rows as the list
// groups: one user's, archived ones apart.
func (s *Store) TorrentTimes(ctx context.Context, d Download) (added time.Time, completed *time.Time, err error) {
	if d.InfoHash == "" {
		if d.Status == StatusCompleted {
			completed = d.CompletedAt
		}
		return d.CreatedAt, completed, nil
	}
	var first, last sql.NullTime
	lower, upper := hashSpellings(d.InfoHash)
	err = s.db.QueryRowContext(ctx, `SELECT min(created_at),
	   CASE WHEN bool_and(status = ? AND completed_at IS NOT NULL) THEN max(completed_at) END
	 FROM downloads WHERE user_id = ? AND info_hash IN (?, ?) AND (archived_at IS NOT NULL) = ?`,
		StatusCompleted, d.UserID, lower, upper, d.Archived()).Scan(&first, &last)
	if err != nil {
		return time.Time{}, nil, err
	}
	if last.Valid {
		completed = &last.Time
	}
	if !first.Valid { // the row was deleted meanwhile
		return d.CreatedAt, completed, nil
	}
	return first.Time, completed, nil
}
