package downloads

import (
	"context"
	"strings"
)

// MaxLookup bounds the torrents of one ForTorrents.
const MaxLookup = 1000

// ForTorrents returns every row the user has of the given torrents, archived
// ones included. Unlike List it is never cut short: it answers what must not
// be downloaded twice.
func (s *Store) ForTorrents(ctx context.Context, userID int, hashes []string) ([]Download, error) {
	lower := make([]string, len(hashes))
	for i, h := range hashes {
		lower[i] = strings.ToLower(h)
	}
	rows, err := s.db.QueryContext(ctx, dlSelect+"WHERE user_id=? AND lower(info_hash) = ANY(?) ORDER BY id", userID, lower)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSlice(rows)
}
