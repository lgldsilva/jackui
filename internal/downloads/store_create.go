package downloads

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

// execer is the subset of *sql.DB / *sql.Tx the row helpers need, so the same
// SQL runs inside and outside a transaction.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Add is the only way a torrent somebody asked for enters the queue. The rows,
// their final state (paused, priority, place in the queue), the torrent's
// preferences and p.Then are one transaction: the worker, on this node or
// another, sees the download as asked or not at all.
//
// A file the owner already has keeps its row: a paused or failed one goes back
// to the queue and what p names replaces what was stored.
func (s *Store) Add(ctx context.Context, p AddParams) (*AddResult, error) {
	if p.OnlyNew {
		p.InfoHash = strings.ToLower(p.InfoHash)
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := s.addIn(ctx, tx, p)
	if p.OnlyNew && isUniqueViolation(err) {
		// Someone who does not take the lock (an older release, a linked copy)
		// added the torrent meanwhile.
		_ = tx.Rollback()
		row, err := s.anyRowOf(ctx, s.db, p.UserID, p.InfoHash)
		return foundRow(row), err
	}
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.limitsChanged(p.InfoHash)
	return res, nil
}

func foundRow(row *Download) *AddResult {
	if row == nil {
		return &AddResult{}
	}
	return &AddResult{Rows: []*Download{row}, Requeued: 1}
}

func (s *Store) addIn(ctx context.Context, tx *dbutil.Tx, p AddParams) (*AddResult, error) {
	if err := lockTorrent(ctx, tx, p.UserID, p.InfoHash); err != nil {
		return nil, err
	}
	have, err := s.anyRowOf(ctx, tx, p.UserID, p.InfoHash)
	if err != nil {
		return nil, err
	}
	if have != nil && p.OnlyNew {
		return foundRow(have), nil
	}
	if err := savePrefs(ctx, tx, p, have == nil); err != nil {
		return nil, err
	}
	res, err := s.addRows(ctx, tx, p)
	if err != nil {
		return nil, err
	}
	if p.QueueTop {
		if err := s.moveToTop(ctx, tx, res.Rows); err != nil {
			return nil, err
		}
	}
	if p.Then != nil {
		if err := p.Then(ctx, tx, res.Rows[0]); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// addRows writes one row per file. Every read goes through x: it must see the
// rows this same transaction already wrote.
func (s *Store) addRows(ctx context.Context, x execer, p AddParams) (*AddResult, error) {
	kept, err := keptCategory(ctx, x, p)
	if err != nil {
		return nil, err
	}
	res := &AddResult{Rows: make([]*Download, 0, len(p.Files))}
	for _, f := range p.Files {
		d := p.row(f)
		row, err := s.getByKeyWith(ctx, x, d.UserID, d.InfoHash, d.FileIndex)
		switch {
		case err == nil:
			res.Requeued++
			err = readd(ctx, x, row, p)
		case errors.Is(err, sql.ErrNoRows):
			res.Created++
			d.Category = cmp.Or(d.Category, kept)
			row, err = s.insertRow(ctx, x, d)
		}
		if err != nil {
			return nil, err
		}
		res.Rows = append(res.Rows, row)
	}
	return res, nil
}

func (s *Store) insertRow(ctx context.Context, x execer, d Download) (*Download, error) {
	var id int
	err := x.QueryRowContext(ctx, `
		INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet, tracker, category, status, priority, source, dest_base, dest_subdir, queued_since, seed_after)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP, ?) RETURNING id
	`, d.UserID, d.InfoHash, d.FileIndex, d.FilePath, d.FileSize, d.Name, d.Magnet, d.Tracker, d.Category, d.Status, d.Priority, d.Source, d.DestBase, d.DestSubdir, d.SeedAfter).Scan(&id)
	if err != nil {
		return nil, err
	}
	return s.getWith(ctx, x, d.UserID, id)
}

// keptCategory is the category of the owner's newest categorized row of the
// torrent, or "". A new selection of a torrent they already have must not be
// filed away from it just because the request named no category. Never across
// the *arr boundary: there the category is the *arr's label and names a shared
// folder.
func keptCategory(ctx context.Context, x execer, p AddParams) (string, error) {
	if p.Category != "" {
		return "", nil
	}
	var category string
	err := x.QueryRowContext(ctx, `SELECT category FROM downloads
		WHERE user_id=? AND info_hash=? AND category<>'' AND (source=?)=? ORDER BY id DESC LIMIT 1`,
		p.UserID, p.InfoHash, SourceArr, p.Source == SourceArr).Scan(&category)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return category, err
}

// Create adds one row with the default options, or returns the one the user
// already has for that file (see Add).
func (s *Store) Create(ctx context.Context, d Download) (*Download, error) {
	if !validPriority(d.Priority) {
		d.Priority = ""
	}
	res, err := s.Add(ctx, AddParams{
		UserID: d.UserID, InfoHash: d.InfoHash, Magnet: d.Magnet, Name: d.Name,
		Tracker: d.Tracker, Category: d.Category, Source: d.Source,
		DestBase: d.DestBase, DestSubdir: d.DestSubdir, Priority: d.Priority,
		Files: []AddFile{{Index: d.FileIndex, Path: d.FilePath, Size: d.FileSize}},
	})
	if err != nil {
		return nil, err
	}
	return res.Rows[0], nil
}

// EnqueueMagnet queues the ENTIRE torrent behind a bare magnet, before any of
// its metadata is known. Used by automation (watchlist auto-download): with no
// one there to pick files, choosing the single best one would leave a season
// pack, an album or a sidecar subtitle behind. added is false when the owner
// already has the torrent (AddParams.OnlyNew).
func (s *Store) EnqueueMagnet(ctx context.Context, userID int, infoHash, name, magnet, tracker string) (added bool, err error) {
	res, err := s.Add(ctx, AddParams{
		UserID: userID, InfoHash: infoHash, Magnet: magnet, Name: name, Tracker: tracker,
		Source: SourceWatchlist, Files: WholeTorrent(), OnlyNew: true,
	})
	return err == nil && res.Created > 0, err
}
