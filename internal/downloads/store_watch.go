package downloads

import (
	"context"
	"database/sql"
	"errors"
)

// WatchOptions are a watched row's start flags: Paused adds it paused;
// SeedAfter keeps it seeding once completed (Download.SeedAfter).
type WatchOptions struct {
	Paused, SeedAfter bool
}

// EnqueueWatched enqueues a WHOLE torrent (FileIndexWholeTorrent) for the
// watch folder. A dropped file never touches the owner's own downloads: when
// they already have the torrent it returns that row with inserted=false
// (AddParams.OnlyNew).
func (s *Store) EnqueueWatched(ctx context.Context, d Download, opt WatchOptions, after AfterEnqueue) (row *Download, inserted bool, err error) {
	if d.UserID == 0 {
		return nil, false, errors.New("userID is required")
	}
	res, err := s.Add(ctx, AddParams{
		UserID: d.UserID, InfoHash: d.InfoHash, Magnet: d.Magnet, Name: d.Name,
		Category: d.Category, Source: d.Source, DestBase: d.DestBase, DestSubdir: d.DestSubdir,
		Files: WholeTorrent(), Paused: opt.Paused, SeedAfter: &opt.SeedAfter,
		OnlyNew: true, Then: after,
	})
	if err != nil || len(res.Rows) == 0 {
		return nil, false, err
	}
	return res.Rows[0], res.Created > 0, nil
}

const sqlAnyRow = dlSelect + "WHERE user_id=? AND info_hash IN (?, ?) ORDER BY id LIMIT 1"

// anyRowOf returns the owner's oldest row of the torrent, or nil.
func (s *Store) anyRowOf(ctx context.Context, x execer, userID int, infoHash string) (*Download, error) {
	lower, upper := hashSpellings(infoHash)
	row, err := scanRow(x.QueryRowContext(ctx, sqlAnyRow, userID, lower, upper)) // NOSONAR: go:S2077 — compile-time constant query, every value is a bind parameter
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
