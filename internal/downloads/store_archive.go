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
		WHERE id=? AND user_id=? AND NOT ` + sqlSeedsPublication + ` RETURNING id`
	sqlArchiveAny = `UPDATE downloads SET archived_at=COALESCE(archived_at, CURRENT_TIMESTAMP)
		WHERE id=? AND NOT ` + sqlSeedsPublication + ` RETURNING id`
	sqlUnarchiveForUser = `UPDATE downloads SET archived_at=NULL WHERE id=? AND user_id=? AND NOT ` + sqlSeedsPublication + ` RETURNING id`
	sqlUnarchiveAny     = `UPDATE downloads SET archived_at=NULL WHERE id=? AND NOT ` + sqlSeedsPublication + ` RETURNING id`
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
	// The UPDATE's own outcome decides (not a re-read of archived_at, which a
	// concurrent flip could change in between): no row updated but the row
	// is the caller's → only the publication guard can have refused it.
	var updated int
	err := s.db.QueryRowContext(ctx, archiveQuery(isAdmin, archived), archiveArgs(id, userID, isAdmin)...).Scan(&updated)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	row, lerr := s.lookupForDelete(ctx, id, userID, isAdmin)
	if lerr == nil && row != nil && errors.Is(err, sql.ErrNoRows) {
		return row, ErrSeedsPublication
	}
	if row != nil {
		s.limitsChanged(row.InfoHash)
	}
	return row, lerr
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

const sqlOtherLiveRow = `SELECT EXISTS (SELECT 1 FROM downloads
		WHERE info_hash IN (?, ?) AND id <> ? AND archived_at IS NULL
		  AND (status IN (?, ?, ?) OR (status = ? AND seed_stopped_at IS NULL)))`

// OtherLiveRow reports whether a row other than exceptID (any owner) still
// needs torrent infoHash running: not archived, and either wanting data
// (queued/downloading/moving) or completed and not seed-stopped. Archiving
// one row must not stop a torrent another row still downloads or seeds.
func (s *Store) OtherLiveRow(ctx context.Context, infoHash string, exceptID int) (bool, error) {
	var found bool
	lower, upper := hashSpellings(infoHash)
	err := s.db.QueryRowContext(ctx, sqlOtherLiveRow, lower, upper, exceptID, StatusQueued, StatusDownloading, StatusMoving, StatusCompleted).Scan(&found)
	return found, err
}

// OtherUserSeeds reports whether a user other than userID seeds the torrent: a
// completed row, neither archived nor stopped. An unfinished one does not count:
// the streamer itself refuses to drop a torrent that is downloading.
func (s *Store) OtherUserSeeds(ctx context.Context, infoHash string, userID int) (bool, error) {
	var found bool
	lower, upper := hashSpellings(infoHash)
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM downloads
		WHERE info_hash IN (?, ?) AND user_id <> ? AND archived_at IS NULL
		  AND status = ? AND seed_stopped_at IS NULL)`, lower, upper, userID, StatusCompleted).Scan(&found)
	return found, err
}

// ListArchivedBrief returns every archived row (any owner) for the worker's
// archive sweep — only what the sweep reads (id, owner, hash, name, status),
// grouped by torrent (ordered by info_hash).
func (s *Store) ListArchivedBrief(ctx context.Context) ([]Download, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, user_id, lower(info_hash), name, status FROM downloads
		WHERE archived_at IS NOT NULL ORDER BY lower(info_hash), id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Download
	for rows.Next() {
		var d Download
		if err := rows.Scan(&d.ID, &d.UserID, &d.InfoHash, &d.Name, &d.Status); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// LiveStatusesNamed returns the statuses of the non-archived rows of torrent
// name (any owner): the sweep keeps a demoted name's data retained while one
// of them still needs it.
func (s *Store) LiveStatusesNamed(ctx context.Context, name string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT status FROM downloads WHERE name = ? AND archived_at IS NULL`, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var st string
		if err := rows.Scan(&st); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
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
