package downloads

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// Field setters/updates of the store — extracted from store.go.
// SetStatus updates the lifecycle column and clears the error message when
// transitioning back to an active state. Scoped by user_id so a row can only be
// mutated by its owner (defense-in-depth: handlers also check ownership, the
// worker passes the row's own UserID).
func (s *Store) SetStatus(ctx context.Context, userID, id int, status string) error {
	if !validStatus(status) {
		return fmt.Errorf(errInvalidStatus, status)
	}
	var err error
	switch status {
	case StatusDownloading:
		_, err = s.db.ExecContext(ctx, `
			UPDATE downloads SET status=?, error='',
			started_at = COALESCE(started_at, CURRENT_TIMESTAMP)
			WHERE id=? AND user_id=?`, status, id, userID)
	case StatusCompleted:
		// Reaching completed again (re-download / re-queue) re-enables auto-seeding.
		_, err = s.db.ExecContext(ctx, `
			UPDATE downloads SET status=?, completed_at=CURRENT_TIMESTAMP, seed_stopped_at=NULL WHERE id=? AND user_id=?`,
			status, id, userID)
	case StatusPaused:
		// Pausing only applies to LIVE rows. A terminal row (completed/failed) that
		// flipped to `paused` got stranded: Requeue refuses to leave `completed`, so
		// the follow-up resume was a no-op, and the card lost its completed-only
		// actions (promote / stop-seed / open-local) — the item stayed in the list
		// with no way to remove it while keeping the files. Same exclusion
		// SetStatusForUser (pause-all) has always applied.
		_, err = s.db.ExecContext(ctx, `
			UPDATE downloads SET status=? WHERE id=? AND user_id=? AND status NOT IN (?, ?)`,
			status, id, userID, StatusCompleted, StatusFailed)
	default:
		_, err = s.db.ExecContext(ctx, `UPDATE downloads SET status=? WHERE id=? AND user_id=?`, status, id, userID)
	}
	return err
}

// SetStatusForUser updates status for ALL non-terminal rows owned by userID.
// Terminal statuses (completed, failed) are left unchanged, and so are archived
// rows: they resume on unarchive with the status they had (Pause-All).
func (s *Store) SetStatusForUser(ctx context.Context, userID int, status string) (int64, error) {
	if !validStatus(status) {
		return 0, fmt.Errorf(errInvalidStatus, status)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE downloads SET status=? WHERE id IN (SELECT id FROM downloads
		WHERE user_id=? AND status NOT IN (?, ?) AND archived_at IS NULL ORDER BY id FOR UPDATE)`,
		status, userID, StatusCompleted, StatusFailed)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// SetStatusByIDs updates status for specific download IDs owned by userID.
func (s *Store) SetStatusByIDs(ctx context.Context, userID int, ids []int, status string) (int64, error) {
	if !validStatus(status) {
		return 0, fmt.Errorf(errInvalidStatus, status)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	// Same terminal guard as SetStatus: a batch pause over a mixed selection
	// skips the finished rows instead of stranding them, and the returned count
	// reflects only the rows actually paused (the UI reports it back).
	res, err := s.db.ExecContext(ctx, `UPDATE downloads SET status=? WHERE id IN (SELECT id FROM downloads
		WHERE user_id=? AND id = ANY(?) AND NOT (?::boolean AND status IN (?, ?)) ORDER BY id FOR UPDATE)`,
		status, userID, int64s(ids), status == StatusPaused, StatusCompleted, StatusFailed)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// failDownloading records a terminal init failure only while the row is active.
func (s *Store) failDownloading(ctx context.Context, d Download, msg string) (bool, error) {
	return changedRow(s.db.ExecContext(ctx, `UPDATE downloads SET status=?, error=?
		WHERE id=? AND user_id=? AND status=? AND archived_at IS NULL`,
		StatusFailed, msg, d.ID, d.UserID, StatusDownloading))
}

// SetError flips a download into `failed` with a captured error message. Scoped
// by user_id (the worker passes the row's own UserID).
func (s *Store) SetError(ctx context.Context, userID, id int, msg string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE downloads SET status=?, error=? WHERE id=? AND user_id=?`,
		StatusFailed, msg, id, userID)
	return err
}

// SetActiveMagnet persists an alternative active source magnet (EffectiveMagnet
// then prefers it). Used when the original source — typically an ephemeral
// indexer .torrent URL — dies (404) and the worker falls back to a bare
// info_hash magnet, so later retries/reboots skip the dead URL. Scoped by user_id.
func (s *Store) SetActiveMagnet(ctx context.Context, userID, id int, magnet string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE downloads SET active_magnet=? WHERE id=? AND user_id=?`, magnet, id, userID)
	return err
}

// SetFilePath updates the on-disk path after the worker moves a completed file
// to the download directory. Scoped by user_id (worker passes the row's own UserID).
func (s *Store) SetFilePath(ctx context.Context, userID, id int, path string) error {
	return s.updatePath(ctx, `UPDATE downloads SET file_path=? WHERE id=? AND user_id=?`, path, id, userID)
}

// SetPromotedPath never repoints a row another move already changed.
func (s *Store) SetPromotedPath(ctx context.Context, d Download, dst string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := useFiles(ctx, tx); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE downloads SET file_path=? WHERE id=? AND user_id=? AND file_path=?
		AND NOT keep_seeding AND COALESCE(linked,0)=0`, dst, d.ID, d.UserID, d.FilePath)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}

// Repath follows files that moved from one place to another: every row, of any user,
// at from or below it. It returns the rows as they are now; all change, or none.
func (s *Store) Repath(ctx context.Context, from, to string) ([]Download, error) {
	from, to = strings.TrimRight(from, "/"), strings.TrimRight(to, "/")
	if from == "" {
		return nil, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := useFiles(ctx, tx); err != nil {
		return nil, err
	}
	moved, err := queryStrict(ctx, tx, `UPDATE downloads SET file_path = ?::text || substr(file_path, char_length(?::text) + 1)
		WHERE id IN (SELECT id FROM downloads WHERE file_path = ? OR starts_with(file_path, ?) ORDER BY id FOR UPDATE)
		RETURNING `+dlColumns, to, from, from, from+"/")
	if err != nil {
		return nil, err
	}
	return moved, tx.Commit()
}

// UpdateName records the actual torrent folder name resolved from metadata.
// The row is created with the search-result title, but the real torrent name
// (t.Name()) is what the streamer registers for eviction protection — they
// often differ. Persisting the real name keeps the boot-time RegisterDownload
// in NewWorker consistent so a restart doesn't protect the wrong path.
func (s *Store) UpdateName(ctx context.Context, userID, id int, name string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE downloads SET name=? WHERE id=? AND user_id=?`, name, id, userID)
	return err
}

// SetCategory updates the download's category/label. Used by the Transmission RPC
// (torrent-set "labels"). Scoped by user_id.
func (s *Store) SetCategory(ctx context.Context, userID, id int, category string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE downloads SET category=? WHERE id=? AND user_id=?`, category, id, userID)
	return err
}

// UpdateMetadata updates the resolved torrent name, file path inside the torrent, and file size in bytes.
// Called by the background worker once torrent metadata is fully resolved.
func (s *Store) UpdateMetadata(ctx context.Context, userID, id int, name string, filePath string, fileSize int64) error {
	return s.updatePath(ctx, `UPDATE downloads SET name=?, file_path=?, file_size=? WHERE id=? AND user_id=?`, name, filePath, fileSize, id, userID)
}

// SetCompletionDest freezes the per-torrent destination dir resolved once metadata
// is known, so the completion finalize uses a stable path even if completionBaseDir's
// inputs (category, auto-promote) change later. Non-fatal (next finalize falls back).
func (s *Store) SetCompletionDest(ctx context.Context, userID, id int, dest string) error {
	return s.updatePath(ctx, `UPDATE downloads SET completion_dest=? WHERE id=? AND user_id=?`, dest, id, userID)
}

// UpdateProgress records the latest bytes_downloaded — called periodically
// by the worker. Errors are non-fatal; the next tick will retry. Scoped by
// user_id (worker passes the row's own UserID).
func (s *Store) UpdateProgress(ctx context.Context, userID, id int, bytes int64) error {
	return s.UpdateProgressBatch(ctx, []ProgressUpdate{{UserID: userID, ID: id, Bytes: bytes}})
}

// ProgressUpdate is one row's freshly-sampled byte count, batched by the worker.
type ProgressUpdate struct {
	UserID int
	ID     int
	Bytes  int64
}

// StopSeed marks a download row as explicitly seed-stopped so
// autoSeedCompleted will NOT reactivate it on the next boot. The files stay on
// disk; this only stops the automatic swarm rejoin. Idempotent. Works for ANY
// status — the old status='completed' guard made a paused row silently skip
// the mark (pause→stop didn't stick).
func (s *Store) StopSeed(ctx context.Context, userID, id int) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE downloads SET seed_stopped_at=CURRENT_TIMESTAMP
		WHERE id=? AND user_id=?`,
		id, userID)
	return err
}

// ResumeSeed clears the explicit seed-stop mark, re-enabling auto-seeding for
// this completed row. Used when the user explicitly resumes seeding.
func (s *Store) ResumeSeed(ctx context.Context, userID, id int) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE downloads SET seed_stopped_at=NULL
		WHERE id=? AND user_id=?`,
		id, userID)
	return err
}

// StopSeedByInfoHash marks every row for this user/info_hash as seed-stopped.
// Used by the streaming "remove torrent" action, which drops the active swarm
// handle and must also prevent the next boot's auto-seed from bringing the
// same hash back. Any status: the completed-only guard let a paused row
// resurrect on the next boot.
func (s *Store) StopSeedByInfoHash(ctx context.Context, userID int, infoHash string) error {
	if infoHash == "" {
		return nil
	}
	lower, upper := hashSpellings(infoHash)
	_, err := s.db.ExecContext(ctx, `
		UPDATE downloads SET seed_stopped_at=CURRENT_TIMESTAMP
		WHERE id IN (SELECT id FROM downloads WHERE user_id=? AND info_hash IN (?, ?) ORDER BY id FOR UPDATE)`,
		userID, lower, upper)
	return err
}

// UpdateProgressBatch writes the per-file progress of an entire torrent group in
// ONE transaction. The aggregate-by-torrent tick samples the live *torrent.Torrent
// once and records each selected file's BytesCompleted on its own row, so a
// 389-file pack costs one tx instead of 389 separate UPDATEs (the I/O the OOM fix
// targets). With MaxOpenConns(1) the single tx also serializes cleanly. A nil/
// empty batch is a no-op.
func (s *Store) UpdateProgressBatch(ctx context.Context, items []ProgressUpdate) error {
	return s.updateProgress(ctx, items, goalEvidence{})
}
func (s *Store) updateProgress(ctx context.Context, items []ProgressUpdate, e goalEvidence) error {
	if len(items) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `UPDATE downloads SET bytes_downloaded=? WHERE id=? AND user_id=?`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	items = slices.SortedFunc(slices.Values(items), func(a, b ProgressUpdate) int { return a.ID - b.ID }) // see row_locks.go
	ids := make([]int, 0, len(items))
	for _, it := range items {
		res, err := stmt.ExecContext(ctx, it.Bytes, it.ID, it.UserID)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			ids = append(ids, it.ID)
		}
	}
	if err := e.changed(ctx, tx, ids); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// RequestLocalSeed keeps a verified local row eligible for seed on reboot.
func (s *Store) RequestLocalSeed(ctx context.Context, d *Download) (bool, error) {
	lower, upper := hashSpellings(d.InfoHash)
	result, err := s.db.ExecContext(ctx, `UPDATE downloads SET seed_after=true,seed_stopped_at=NULL
 WHERE user_id=? AND id=? AND info_hash IN (?, ?) AND status='completed' AND archived_at IS NULL AND NOT keep_seeding
 AND seed_stopped_at IS NOT DISTINCT FROM ?`, d.UserID, d.ID, lower, upper, d.SeedStoppedAt)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}
