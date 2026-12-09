package downloads

import (
	"context"
	"database/sql"
	"errors"
)

// Archive is a pause that also hides the row: an archived row keeps its status,
// its files and its seed flags, but nothing runs for it — the worker's active
// set (ListActive), the scheduler (ListSchedulable, PromoteToDownloading) and
// the boot seeding (shouldAutoSeed, pinKeptSeed) all skip it. Unarchiving
// clears archived_at and the row behaves exactly as before.
//
// Statements are literal constants (no concatenation): the owner-scoped and
// the admin form are two fixed queries.
const (
	sqlArchiveForUser = `UPDATE downloads SET archived_at=COALESCE(archived_at, CURRENT_TIMESTAMP)
		WHERE id=? AND user_id=?`
	sqlArchiveAny = `UPDATE downloads SET archived_at=COALESCE(archived_at, CURRENT_TIMESTAMP)
		WHERE id=?`
	sqlUnarchiveForUser = `UPDATE downloads SET archived_at=NULL WHERE id=? AND user_id=?`
	sqlUnarchiveAny     = `UPDATE downloads SET archived_at=NULL WHERE id=?`
)

// SetArchivedScoped archives (archived=true) or unarchives one row and returns
// it as it is AFTER the change, or nil when no row matches. Idempotent:
// archiving an archived row keeps its original archived_at. Scoped like
// DeleteScoped: an admin may act on any row, anyone else only on their own.
func (s *Store) SetArchivedScoped(ctx context.Context, userID, id int, isAdmin, archived bool) (*Download, error) {
	if _, err := s.db.ExecContext(ctx, archiveQuery(isAdmin, archived), archiveArgs(id, userID, isAdmin)...); err != nil {
		return nil, err
	}
	return s.lookupForDelete(ctx, id, userID, isAdmin)
}

func archiveQuery(isAdmin, archived bool) string {
	switch {
	case archived && isAdmin:
		return sqlArchiveAny
	case archived:
		return sqlArchiveForUser
	case isAdmin:
		return sqlUnarchiveAny
	default:
		return sqlUnarchiveForUser
	}
}

func archiveArgs(id, userID int, isAdmin bool) []any {
	if isAdmin {
		return []any{id}
	}
	return []any{id, userID}
}

// errNoArchiveRow is returned by IsArchived for a row that does not exist.
var errNoArchiveRow = errors.New("downloads: no such row")

// IsArchived re-reads whether row id is archived (any owner). Used by the
// worker before it re-activates a torrent off the tick (post-move reseed), so
// a row archived while its move ran stays inactive.
func (s *Store) IsArchived(ctx context.Context, id int) (bool, error) {
	var archived bool
	err := s.db.QueryRowContext(ctx, `SELECT archived_at IS NOT NULL FROM downloads WHERE id=?`, id).Scan(&archived)
	if errors.Is(err, sql.ErrNoRows) {
		return false, errNoArchiveRow
	}
	return archived, err
}

// OtherLiveRow reports whether a row other than exceptID (any owner) still
// needs torrent infoHash running: not archived, and either wanting data
// (queued/downloading/moving) or completed and not seed-stopped. Archiving
// one row must not stop a torrent another row still downloads or seeds.
func (s *Store) OtherLiveRow(ctx context.Context, infoHash string, exceptID int) (bool, error) {
	var found bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM downloads
		WHERE info_hash = ? AND id <> ? AND archived_at IS NULL
		  AND (status IN (?, ?, ?) OR (status = ? AND seed_stopped_at IS NULL)))`,
		infoHash, exceptID, StatusQueued, StatusDownloading, StatusMoving, StatusCompleted).Scan(&found)
	return found, err
}
