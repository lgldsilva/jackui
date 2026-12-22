package downloads

import (
	"context"
	"database/sql"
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
	if existing, err := s.GetByKey(ctx, d.UserID, hash, d.FileIndex); err == nil || !errors.Is(err, sql.ErrNoRows) {
		return existing, err
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet, tracker, category,
			status, bytes_downloaded, completed_at, keep_seeding, priority)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP, true, ?)
		ON CONFLICT (user_id, info_hash, file_index) DO NOTHING`,
		d.UserID, hash, d.FileIndex, d.FilePath, d.FileSize, d.Name, d.Magnet, d.Tracker, d.Category,
		StatusCompleted, d.FileSize, PriorityNormal)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err == nil && n > 0 {
		s.limitsChanged(hash)
	}
	return s.GetByKey(ctx, d.UserID, hash, d.FileIndex)
}

// OtherCompletedRow reports whether a completed, non-archived row other than
// exceptID (any owner) holds infoHash (an archived row does not seed): the Drive seed reconciler must not stop (nor forget
// the persisted auto-seed of) a torrent another download still seeds.
func (s *Store) OtherCompletedRow(ctx context.Context, infoHash string, exceptID int) (bool, error) {
	return s.OtherCompletedRowExcept(ctx, infoHash, []int64{int64(exceptID)})
}

const sqlOtherCompletedRow = `SELECT EXISTS (SELECT 1 FROM downloads
		WHERE info_hash IN (?, ?) AND NOT (id = ANY(?)) AND status = ? AND archived_at IS NULL)`

// OtherCompletedRowExcept is OtherCompletedRow excluding every row in
// exceptIDs: the rows of a whole multi-file pack being stopped together.
func (s *Store) OtherCompletedRowExcept(ctx context.Context, infoHash string, exceptIDs []int64) (bool, error) {
	if exceptIDs == nil {
		exceptIDs = []int64{}
	}
	var found bool
	lower, upper := hashSpellings(infoHash)
	err := s.db.QueryRowContext(ctx, sqlOtherCompletedRow, lower, upper, exceptIDs, StatusCompleted).Scan(&found)
	return found, err
}
