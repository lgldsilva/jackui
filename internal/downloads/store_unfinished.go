package downloads

import (
	"context"
	"path/filepath"
)

// UnfinishedPaths returns the files and folders a download that has not finished
// writes to, whatever its state (queued, paused and failed ones can resume), and
// both ends of every pending move. What is there now may still change.
func (s *Store) UnfinishedPaths(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT file_path FROM downloads WHERE status <> ?
		UNION SELECT completion_dest FROM downloads WHERE status <> ?`, StatusCompleted, StatusCompleted)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		// Until the metadata arrives file_path is relative to the torrent.
		if filepath.IsAbs(path) {
			out = append(out, filepath.Clean(path))
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	moving, err := s.PendingMovePaths(ctx)
	return append(out, moving...), err
}
