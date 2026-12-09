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
// Statements are compile-time constants: the owner-scoped and the admin form
// are fixed queries.
const (
	sqlArchiveForUser = `UPDATE downloads SET archived_at=COALESCE(archived_at, CURRENT_TIMESTAMP)
		WHERE id=? AND user_id=? AND NOT ` + sqlSeedsPublication
	sqlArchiveAny = `UPDATE downloads SET archived_at=COALESCE(archived_at, CURRENT_TIMESTAMP)
		WHERE id=? AND NOT ` + sqlSeedsPublication
	sqlUnarchiveForUser = `UPDATE downloads SET archived_at=NULL WHERE id=? AND user_id=? AND NOT ` + sqlSeedsPublication
	sqlUnarchiveAny     = `UPDATE downloads SET archived_at=NULL WHERE id=? AND NOT ` + sqlSeedsPublication
	// sqlSeedsPublication matches the keep_seeding row a Drive publication
	// seeds through: its archive state belongs to the publication (PUT/DELETE
	// /publication/intents/:id/archive flips both together).
	sqlSeedsPublication = `(keep_seeding AND EXISTS (SELECT 1 FROM publication_intents p
		WHERE p.seed_download_id = downloads.id))`
)

// ErrSeedsPublication is returned by SetArchivedScoped for the row a Drive
// publication seeds through: archive or unarchive the publication instead,
// or the two would disagree (and the seed reconciler parks a seed once per
// archive).
var ErrSeedsPublication = errors.New("downloads: this row seeds a Drive publication; archive the publication instead")

// SetArchivedScoped archives (archived=true) or unarchives one row and returns
// it as it is AFTER the change, or nil when no row matches. Idempotent:
// archiving an archived row keeps its original archived_at. Scoped like
// DeleteScoped: an admin may act on any row, anyone else only on their own.
// A publication's seed row that would change returns ErrSeedsPublication
// (with the unchanged row).
func (s *Store) SetArchivedScoped(ctx context.Context, userID, id int, isAdmin, archived bool) (*Download, error) {
	if _, err := s.db.ExecContext(ctx, archiveQuery(isAdmin, archived), archiveArgs(id, userID, isAdmin)...); err != nil {
		return nil, err
	}
	row, err := s.lookupForDelete(ctx, id, userID, isAdmin)
	if err == nil && row != nil && row.Archived() != archived {
		return row, ErrSeedsPublication
	}
	return row, err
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

// ListArchived returns every archived row (any owner), for the worker's
// archive sweep.
func (s *Store) ListArchived(ctx context.Context) ([]Download, error) {
	rows, err := s.db.QueryContext(ctx, dlSelect+"WHERE archived_at IS NOT NULL ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSlice(rows)
}

// ArchivedOnlyHashes returns the (lower-case) info hashes whose download rows
// are ALL archived: the boot seed resume skips them, so an item archived on an
// edge node (no worker there) or right before a restart does not come back.
func (s *Store) ArchivedOnlyHashes(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT lower(info_hash) FROM downloads
		WHERE info_hash <> '' GROUP BY lower(info_hash) HAVING bool_and(archived_at IS NOT NULL)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]bool)
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out[h] = true
	}
	return out, rows.Err()
}
