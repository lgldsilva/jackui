package downloads

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// execer is the subset of *sql.DB / *sql.Tx that createOne needs. Sharing it lets
// Create (autocommit) and BatchCreate (single transaction) run the SAME idempotent
// insert logic — no duplicated SQL, and a partial failure inside a batch can roll
// the whole thing back (all-or-nothing).
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// createOne runs the idempotent enqueue for a single row against `x` (a DB or a
// Tx): validate → re-queue an existing paused/failed row (GetByKey) → otherwise
// INSERT. It returns the resulting row plus `inserted` (true only for a fresh
// INSERT; false when an existing row was returned/re-queued). BOTH reads and
// writes go through `x`: in a batch (x is an open Tx) the idempotency read must
// SEE the rows inserted earlier in the SAME transaction, so it can't read off
// s.db (a different connection that wouldn't see the uncommitted writes).
func (s *Store) createOne(ctx context.Context, x execer, d Download, kept keptCategories) (row *Download, inserted bool, err error) {
	if d.InfoHash == "" || d.Magnet == "" {
		return nil, false, errors.New("infoHash and magnet are required")
	}
	if d.FileIndex < FileIndexWholeTorrent {
		return nil, false, fmt.Errorf("invalid fileIndex %d (min %d)", d.FileIndex, FileIndexWholeTorrent)
	}
	d.InfoHash = strings.ToLower(d.InfoHash)
	// Try to fetch existing first — idempotent enqueue.
	existing, err := s.getByKeyWith(ctx, x, d.UserID, d.InfoHash, d.FileIndex)
	if errors.Is(err, sql.ErrNoRows) {
		existing, err = nil, nil
	}
	if err != nil {
		return nil, false, err
	}
	if existing != nil {
		if err := requeueExisting(ctx, x, existing, d); err != nil {
			return nil, false, err
		}
		return existing, false, nil
	}
	id, err := insertQueued(ctx, x, d, kept)
	if err != nil {
		return nil, false, err
	}
	got, err := s.getWith(ctx, x, d.UserID, id)
	return got, true, err
}

func insertQueued(ctx context.Context, x execer, d Download, kept keptCategories) (int, error) {
	var err error
	if d.Category == "" {
		if d.Category, err = kept.of(ctx, x, d); err != nil {
			return 0, err
		}
	}
	if !validPriority(d.Priority) {
		d.Priority = PriorityNormal
	}
	var id int64
	err = x.QueryRowContext(ctx, `
		INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet, tracker, category, status, priority, source, dest_base, dest_subdir, queued_since)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP) RETURNING id
	`, d.UserID, d.InfoHash, d.FileIndex, d.FilePath, d.FileSize, d.Name, d.Magnet, d.Tracker, d.Category, StatusQueued, d.Priority, d.Source, d.DestBase, d.DestSubdir).Scan(&id)
	return int(id), err
}

// keptCategories remembers, per (user, info_hash, *arr or not), the category their torrent
// already had: a batch inserts thousands of files and must not re-read all the
// torrent's rows for each.
type keptCategories map[torrentOwner]string

type torrentOwner struct {
	userID   int
	infoHash string
	arr      bool
}

// of is the category of the owner's newest categorized row of the torrent, or
// "". A new selection of a torrent they already have must not be filed away
// from it just because the request named no category. Never across the *arr
// boundary: there the category is the *arr's label and names a shared folder.
func (k keptCategories) of(ctx context.Context, x execer, d Download) (string, error) {
	key := torrentOwner{d.UserID, d.InfoHash, d.Source == SourceArr}
	if category, ok := k[key]; ok {
		return category, nil
	}
	var category string
	lower, upper := hashSpellings(d.InfoHash)
	err := x.QueryRowContext(ctx, `SELECT category FROM downloads
		WHERE user_id=? AND info_hash IN (?, ?) AND category<>'' AND (source=?)=? ORDER BY id DESC LIMIT 1`,
		d.UserID, lower, upper, SourceArr, key.arr).Scan(&category)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	k[key] = category
	return category, nil
}

// requeueExisting applies the idempotent re-enqueue to an already-present row
// (mutating `existing` in place to match): a paused/failed row goes back to the
// queue, and the tracker/category the new request names override. One it leaves
// out keeps its stored value: the category names the folder a download
// completes into, and the *arr promote folder with it. The scheduler honors the active limit, so a re-queue never jumps straight to downloading.
func requeueExisting(ctx context.Context, x execer, existing *Download, d Download) error {
	if err := handToArr(ctx, x, existing, d); err != nil {
		return err
	}
	if existing.Status == StatusPaused || existing.Status == StatusFailed {
		if _, err := x.ExecContext(ctx, `UPDATE downloads SET status=?, error='', queued_since=CURRENT_TIMESTAMP WHERE id=?`, StatusQueued, existing.ID); err != nil {
			return err
		}
		existing.Status = StatusQueued
		existing.Error = ""
	}
	tracker, category := cmp.Or(d.Tracker, existing.Tracker), cmp.Or(d.Category, existing.Category)
	if tracker == existing.Tracker && category == existing.Category {
		return nil
	}
	if _, err := x.ExecContext(ctx, `UPDATE downloads SET tracker=?, category=? WHERE id=?`, tracker, category, existing.ID); err != nil {
		return err
	}
	existing.Tracker, existing.Category = tracker, category
	return nil
}

// handToArr gives a waiting watchlist row to the *arr that now asks for the
// torrent, with the *arr's category: both use the whole-torrent row, and only
// an *arr one completes in its folder with its file names untouched. A row that
// already has a destination stays its owner's: the *arr deletes what it imported.
func handToArr(ctx context.Context, x execer, existing *Download, d Download) error {
	if d.Source != SourceArr || existing.Source != SourceWatchlist {
		return nil
	}
	res, err := x.ExecContext(ctx, `UPDATE downloads SET source=?, category=?
		WHERE id=? AND source=? AND status<>? AND COALESCE(completion_dest, '')=''`,
		SourceArr, d.Category, existing.ID, SourceWatchlist, StatusCompleted)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if n > 0 {
		existing.Source, existing.Category = SourceArr, d.Category
	}
	return err
}

// Create inserts a new download row in `queued` state. The scheduler promotes it
// to `downloading` once a slot is free (active limit). If a row already exists
// for the (user, info_hash, file_index) tuple, returns it unchanged — re-queueing
// an existing download is idempotent.
func (s *Store) Create(ctx context.Context, d Download) (*Download, error) {
	row, _, err := s.createOne(ctx, s.db, d, keptCategories{})
	return row, err
}

// BatchResult reports the outcome of a BatchCreate: every resulting row (in input
// order) plus how many were pre-existing (re-queued / unchanged) vs freshly created.
type BatchResult struct {
	Rows     []*Download
	Created  int // freshly inserted rows
	Requeued int // rows that already existed (idempotent hit)
}

// BatchCreate enqueues N rows (typically every selected file of ONE torrent) in
// a SINGLE transaction: either all rows land or none do. It reuses Create's
// idempotent logic (re-queue paused/failed, dedupe on the UNIQUE key) via
// createOne against the Tx. A failure on any row rolls the whole batch back.
func (s *Store) BatchCreate(ctx context.Context, rows []Download) (*BatchResult, error) {
	if len(rows) == 0 {
		return nil, errors.New("no rows to create")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	kept := keptCategories{}
	res := &BatchResult{Rows: make([]*Download, 0, len(rows))}
	for _, d := range rows {
		created, inserted, err := s.createOne(ctx, tx, d, kept)
		if err != nil {
			_ = tx.Rollback()
			return nil, err
		}
		res.Rows = append(res.Rows, created)
		if inserted {
			res.Created++
		} else {
			res.Requeued++
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return res, nil
}

// EnqueueMagnet queues the ENTIRE torrent behind a bare magnet, before any of
// its metadata is known. Used by automation (watchlist auto-download): with no
// one there to pick files, choosing the single best one would leave a season
// pack, an album or a sidecar subtitle behind.
//
// An owner who already has any row of the torrent (any selection or status,
// archived included) keeps it untouched and nothing is added: automation must
// not resume what they paused nor overlap what they chose. added tells the
// caller which of the two happened.
func (s *Store) EnqueueMagnet(ctx context.Context, userID int, infoHash, name, magnet, tracker string) (added bool, err error) {
	hash := strings.ToLower(infoHash)
	if existing, err := s.anyRowOf(ctx, s.db, userID, hash); err != nil || existing != nil {
		return false, err
	}
	_, added, err = s.createOne(ctx, s.db, Download{
		UserID:    userID,
		InfoHash:  hash,
		FileIndex: FileIndexWholeTorrent,
		Name:      name,
		Magnet:    magnet,
		Tracker:   tracker,
		Source:    SourceWatchlist,
	}, keptCategories{})
	return added, err
}
