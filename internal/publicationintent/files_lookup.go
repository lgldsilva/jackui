package publicationintent

import (
	"context"
	"strings"
)

// MaxFilesLookup bounds the torrents of one FilesOf.
const MaxFilesLookup = 1000

// FileState is one published file, where it goes and how far it got.
type FileState struct {
	AssetID              string
	State                State
	AccountID, LogicalID string
}

const qFilesOf = `SELECT asset_id, state, target_account_id, destination_id FROM publication_intents WHERE owner_id=$1 AND asset_version = ANY($2)
 AND ($3::text[] IS NULL OR id IN (SELECT unnest($3::text[]))) ORDER BY id`

// FilesOf lists every file the owner publishes of the given torrents, to any
// destination, archived and cancelled ones included. Unlike the listings for
// display it is not cut short. Of the intents in only, when it is not nil.
func (s *Store) FilesOf(ctx context.Context, owner int64, hashes, only []string) ([]FileState, error) {
	if !s.valid() || ctx == nil || owner <= 0 || len(hashes) == 0 || len(hashes) > MaxFilesLookup {
		return nil, ErrInvalid
	}
	lower := make([]string, len(hashes))
	for i, h := range hashes {
		lower[i] = strings.ToLower(h)
	}
	rows, err := s.db.QueryContext(ctx, qFilesOf, owner, lower, only)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FileState{}
	for rows.Next() {
		var f FileState
		if err := rows.Scan(&f.AssetID, &f.State, &f.AccountID, &f.LogicalID); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
