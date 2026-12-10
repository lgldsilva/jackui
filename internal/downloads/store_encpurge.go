package downloads

import (
	"context"
	"path/filepath"
	"strings"
)

// Queries behind the encrypted-mount clean-ups. They answer "does any OTHER
// row still own this path?", so a purge or a container replacement never
// touches data a row still points at (a completed library file above all).
// A row holds a path when its file_path is the path itself (a single-file row)
// or one of its ancestors (a whole-torrent row records its directory).

// OtherRowForHash reports whether any row other than exceptID (any owner, any
// status, archived included) still refers to torrent infoHash.
func (s *Store) OtherRowForHash(ctx context.Context, infoHash string, exceptID int) (bool, error) {
	var found bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM downloads
		WHERE info_hash = ? AND id <> ?)`, infoHash, exceptID).Scan(&found)
	return found, err
}

// OtherRowCovers reports whether any row other than exceptID, of any status,
// holds path.
func (s *Store) OtherRowCovers(ctx context.Context, path string, exceptID int) (bool, error) {
	in, args := coverArgs(path)
	var found bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM downloads
		WHERE id <> ? AND file_path IN (`+in+`))`, append([]any{exceptID}, args...)...).Scan(&found) // #nosec G202 -- only "?" placeholders are concatenated
	return found, err
}

// PathHeld reports whether path belongs to someone other than an in-flight
// download of torrent infoHash: a completed row of any torrent, or an active
// (queued, downloading, moving, paused) row of ANOTHER torrent, holds it.
func (s *Store) PathHeld(ctx context.Context, infoHash, path string) (bool, error) {
	in, args := coverArgs(path)
	head := []any{StatusCompleted, infoHash, StatusQueued, StatusDownloading, StatusMoving, StatusPaused}
	var found bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM downloads
		WHERE (status = ? OR (info_hash <> ? AND status IN (?, ?, ?, ?)))
		  AND file_path IN (`+in+`))`, append(head, args...)...).Scan(&found) // #nosec G202 -- only "?" placeholders are concatenated
	return found, err
}

// coverArgs returns the placeholders and values for path and its ancestors.
func coverArgs(path string) (string, []any) {
	paths := pathAndAncestors(path)
	args := make([]any, len(paths))
	for i, p := range paths {
		args[i] = p
	}
	return strings.TrimSuffix(strings.Repeat("?,", len(paths)), ","), args
}

// pathAndAncestors returns path (cleaned) and every parent up to the root.
func pathAndAncestors(path string) []string {
	cur := filepath.Clean(path)
	out := []string{cur}
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return out
		}
		out = append(out, parent)
		cur = parent
	}
}
