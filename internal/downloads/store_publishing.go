package downloads

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

// PublishingFiles returns the file indexes of the torrent that a publication not
// finished yet still reads from this server's disk. The publication names the
// file by torrent and index only, whatever happened to its download row since.
func (s *Store) PublishingFiles(ctx context.Context, infoHash string) (map[int]bool, error) {
	prefix := "torrent/" + strings.ToLower(infoHash) + "/"
	rows, err := dbutil.ReaderFrom(ctx, s.db).QueryContext(ctx, `SELECT source_path FROM publication_intents
		WHERE state NOT IN ('remote_verified', 'failed') AND starts_with(lower(source_path), ?)`, prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]bool{}
	for rows.Next() {
		var source string
		if err := rows.Scan(&source); err != nil {
			return nil, err
		}
		index, err := strconv.Atoi(source[len(prefix):])
		if err != nil {
			return nil, fmt.Errorf("publication source %q: %w", source, err)
		}
		out[index] = true
	}
	return out, rows.Err()
}

// PendingMovePaths returns both ends of every file move (a promotion) that is
// queued, running, or waiting for a retry or a restart.
func (s *Store) PendingMovePaths(ctx context.Context) ([]string, error) {
	rows, err := dbutil.ReaderFrom(ctx, s.db).QueryContext(ctx, `SELECT src FROM pending_transfers UNION SELECT dst FROM pending_transfers`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		out = append(out, filepath.Clean(path))
	}
	return out, rows.Err()
}

// FavoritedByOthers reports whether somebody else than userID has the torrent among
// their favourites, by its hash or by the name of its cache entry, which is how the
// cache recognizes them.
func (s *Store) FavoritedByOthers(ctx context.Context, userID int, infoHash, name string) (found bool, err error) {
	err = dbutil.ReaderFrom(ctx, s.db).QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM favorites
		WHERE user_id <> ? AND (lower(info_hash) = ? OR (name <> '' AND name = ?)))`, userID, strings.ToLower(infoHash), name).Scan(&found)
	return found, err
}
