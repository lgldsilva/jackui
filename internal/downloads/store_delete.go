package downloads

import (
	"context"
	"database/sql"
	"errors"
)

// Delete removes a download row (used for user-initiated cancel).
// Cancelling does NOT erase on-disk pieces — those are cleaned by the
// streamer cache LRU once the torrent is no longer protected.
//
// IDEMPOTENT: a row that is already gone returns nil, not an error. The
// previous "download not found" error turned every double-delete (and
// every admin delete of another user's row before DeleteScoped existed) into a
// 500 the frontend swallowed silently — the 2s poll then re-showed the row, so
// the user saw "clicked Remove, nothing happened". The DELETE is now
// authoritative: once it returns, the row does not exist, whether we removed it
// now or it was already gone.
func (s *Store) Delete(ctx context.Context, userID, id int) error {
	_, err := s.deleteScoped(ctx, id, userID, false)
	return err
}

// DeleteScoped removes a download row, returning the row as it was BEFORE the
// delete (so the caller can drop the torrent / notify the worker by infoHash)
// or nil when no matching row existed. Idempotent: a missing row is not an
// error. When isAdmin is true the delete is NOT scoped to userID — an admin in
// the "all users" view (DownloadsListAll returns rows of every user) can remove
// any row. Without this, store.Delete(adminID, otherUsersRowID) matched 0 rows
// and the row survived — the confirmed root cause of the intermittent
// "sometimes Remove doesn't remove" (it depended on whose row you clicked).
func (s *Store) DeleteScoped(ctx context.Context, userID, id int, isAdmin bool) (*Download, error) {
	return s.deleteScoped(ctx, id, userID, isAdmin)
}

func (s *Store) deleteScoped(ctx context.Context, id, userID int, isAdmin bool) (*Download, error) {
	row, err := s.lookupForDelete(ctx, id, userID, isAdmin)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, nil // already gone — idempotent no-op
	}
	return s.deleteRow(ctx, row, sqlDeleteRow, row.ID, row.UserID)
}

// DeleteArrByHash rechecks the RPC selection under the queue lock. A numeric
// id deliberately keeps DeleteScoped semantics.
func (s *Store) DeleteArrByHash(ctx context.Context, selected Download) (*Download, error) {
	return s.deleteRow(ctx, &selected, sqlDeleteArrByHash, selected.ID, selected.UserID, selected.InfoHash)
}

// DeleteUnchanged deletes a row only while it is still the download the caller saw,
// at the same place: nil when it is gone or was made into another one.
func (s *Store) DeleteUnchanged(ctx context.Context, seen Download) (*Download, error) {
	return s.deleteRow(ctx, &seen, sqlDeleteUnchanged,
		seen.ID, seen.UserID, seen.InfoHash, seen.FileIndex, seen.Status, seen.FilePath, seen.Linked)
}

const sqlDeleteArrByHash = `DELETE FROM downloads WHERE id=? AND user_id=? AND lower(info_hash)=? AND source='arr'
	AND archived_at IS NULL AND NOT keep_seeding AND NOT seed_after RETURNING ` + dlColumns

const sqlDeleteUnchanged = `DELETE FROM downloads WHERE id=? AND user_id=? AND lower(info_hash)=? AND file_index=?
	AND status=? AND file_path=? AND (linked=1)=? RETURNING ` + dlColumns

const sqlDeleteRow = `DELETE FROM downloads WHERE id=? AND user_id=? RETURNING ` + dlColumns

// deleteRow runs query, which deletes row, and, with the last one of the torrent, its preferences. It
// returns the row as it was then, or nil when somebody else deleted it first.
func (s *Store) deleteRow(ctx context.Context, row *Download, query string, args ...any) (*Download, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockQueue(ctx, tx, row.UserID); err != nil {
		return nil, err
	}
	gone, err := scanRow(tx.QueryRowContext(ctx, query, args...)) // NOSONAR: go:S2077 — the callers pass constants
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := dropUnusedPrefs(ctx, tx, gone.UserID, gone.InfoHash); err != nil {
		return nil, err
	}
	if err := recordGoals(ctx, tx, []Download{*gone}, true); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.limitsChanged(gone.InfoHash)
	return gone, nil
}

// lookupForDelete fetches the row a delete is about to remove, honoring the
// same ownership scope as the delete itself. Returns (nil, nil) when no row
// matches — keeping delete idempotent.
func (s *Store) lookupForDelete(ctx context.Context, id, userID int, isAdmin bool) (*Download, error) {
	q := dlSelect + "WHERE id=?"
	args := []any{id}
	if !isAdmin {
		q += " AND user_id=?"
		args = append(args, userID)
	}
	d, err := scanRow(s.db.QueryRowContext(ctx, q, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return d, nil
}
