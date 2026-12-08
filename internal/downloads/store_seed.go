package downloads

import (
	"context"
	"errors"
	"strings"
)

// errInvalidSeedRow refuses a CreateSeedingFromFile row that does not name
// one file of a torrent and the external copy to seed it from.
var errInvalidSeedRow = errors.New("downloads: a seeding row needs infoHash, magnet, a file index and a file path")

// CreateSeedingFromFile records an EXTERNAL copy of one torrent file (e.g. a
// Drive publication mounted on this node) as a completed download that keeps
// seeding: status completed, all bytes present, keep_seeding set. The torrent
// is NOT activated here: the caller pins it and calls EnsureActive, and the
// relocated seed storage then verifies and seeds the copy in place.
//
// Idempotent on (user, info_hash, file_index): when a row already exists (a
// previous call, or the user's own download of that file) it is returned
// untouched.
func (s *Store) CreateSeedingFromFile(ctx context.Context, d Download) (*Download, error) {
	if d.InfoHash == "" || d.Magnet == "" || d.FilePath == "" || d.FileIndex < 0 {
		return nil, errInvalidSeedRow
	}
	hash := strings.ToLower(d.InfoHash)
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet, tracker, category,
			status, bytes_downloaded, completed_at, keep_seeding, priority)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP, true, ?)
		ON CONFLICT (user_id, info_hash, file_index) DO NOTHING`,
		d.UserID, hash, d.FileIndex, d.FilePath, d.FileSize, d.Name, d.Magnet, d.Tracker, d.Category,
		StatusCompleted, d.FileSize, PriorityNormal); err != nil {
		return nil, err
	}
	return s.GetByKey(ctx, d.UserID, hash, d.FileIndex)
}

// KeptSeeds lists every keep_seeding row (any owner): the Drive seeds the
// publication reconciler created, for its orphan sweep.
func (s *Store) KeptSeeds(ctx context.Context) ([]Download, error) {
	rows, err := s.db.QueryContext(ctx, dlSelect+"WHERE keep_seeding ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanSlice(rows)
}
