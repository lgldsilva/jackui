package downloads

import (
	"context"
	"path/filepath"
)

// sqlOwnFileRows: the row of the file itself comes before the whole-torrent
// one. A keep_seeding row is left out: it points at a Drive copy, which is
// handed out only through the publication, where the grant is checked.
const sqlOwnFileRows = `SELECT file_index, file_path, name, status FROM downloads
	WHERE user_id=? AND info_hash IN (?, ?) AND file_index IN (?, ?) AND NOT keep_seeding
	ORDER BY file_index DESC, id`

// OwnFile is what a user's downloads say about one file of a torrent.
type OwnFile struct {
	// Paths are where the user's completed downloads put the file, best
	// first. Nothing says they exist on this node's disks.
	Paths []string
	// Pending: a download that covers the file has not completed.
	Pending bool
}

// OwnFile looks up file fileIndex of infoHash among userID's downloads.
// relPath gives its path inside the torrent, asked only for a whole-torrent
// row.
func (s *Store) OwnFile(ctx context.Context, userID int, infoHash string, fileIndex int, relPath func() string) (OwnFile, error) {
	var out OwnFile
	if s == nil {
		return out, nil
	}
	lower, upper := hashSpellings(infoHash)
	rows, err := s.ownFileRows(ctx, userID, lower, upper, fileIndex, FileIndexWholeTorrent)
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		if r.status != StatusCompleted {
			out.Pending = true
			continue
		}
		path := r.path
		if path != "" && r.index == FileIndexWholeTorrent {
			path = wholeTorrentFilePath(path, r.name, relPath())
		}
		if path != "" && filepath.IsAbs(path) {
			out.Paths = append(out.Paths, path)
		}
	}
	return out, nil
}

type ownFileRow struct {
	index              int
	path, name, status string
}

// ownFileRows reads the rows whole: relPath may query the same pool, and must
// not do it while this one holds a connection.
func (s *Store) ownFileRows(ctx context.Context, args ...any) ([]ownFileRow, error) {
	rows, err := s.db.QueryContext(ctx, sqlOwnFileRows, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ownFileRow
	for rows.Next() {
		var r ownFileRow
		if err := rows.Scan(&r.index, &r.path, &r.name, &r.status); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

const sqlOnlyOwner = `SELECT COALESCE(bool_and(user_id = ? AND NOT keep_seeding), false) FROM downloads WHERE info_hash IN (?, ?)`

// OnlyOwner reports whether every download of infoHash is userID's own, at
// least one exists and none reads a Drive copy (keep_seeding).
func (s *Store) OnlyOwner(ctx context.Context, userID int, infoHash string) (bool, error) {
	if s == nil {
		return false, nil
	}
	lower, upper := hashSpellings(infoHash)
	var only bool
	err := s.db.QueryRowContext(ctx, sqlOnlyOwner, userID, lower, upper).Scan(&only)
	return only, err
}
