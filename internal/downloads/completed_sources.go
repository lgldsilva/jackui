package downloads

import (
	"context"
	"strings"
)

// SourcePaths returns where the user's finished copy of one torrent file is
// kept: the path of the file's own row and of a whole-torrent row (the folder
// or file the torrent was finalized as). A row keeps its path when a re-check
// queues it again, so the status is not asked; rows without a path are left
// out. It reads the database only — nothing on disk is touched.
func (s *Store) SourcePaths(ctx context.Context, userID int, infoHash string, fileIndex int) ([]string, error) {
	if s == nil {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT file_path FROM downloads
		WHERE user_id = ? AND lower(info_hash) = ? AND file_index IN (?, ?) AND file_path != ''`,
		userID, strings.ToLower(infoHash), fileIndex, FileIndexWholeTorrent)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var paths []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		paths = append(paths, p)
	}
	return paths, rows.Err()
}
