package publicationintent

import (
	"context"
	"strings"
)

const qOwnerIdentities = `SELECT id, owner_id, source_path, asset_version, target_account_id, destination_id, remote_dir, display_name
 FROM publication_intents WHERE owner_id = $1 AND ($2 = '' OR asset_version = $2) ORDER BY id`

// OwnerIdentities lists what each of an owner's intents is and where it goes,
// archived ones included, of one torrent or of all (infoHash ""). LIGHT: only
// ID, OwnerID, SourcePath, AssetVersion, TargetAccountID, DestinationID,
// RemoteDir and DisplayName are set, and the list is not cut short.
func (s *Store) OwnerIdentities(ctx context.Context, owner int64, infoHash string) ([]Intent, error) {
	if !s.valid() || ctx == nil || owner <= 0 {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, qOwnerIdentities, owner, strings.ToLower(infoHash))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Intent{}
	for rows.Next() {
		var in Intent
		if err := rows.Scan(&in.ID, &in.OwnerID, &in.SourcePath, &in.AssetVersion, &in.TargetAccountID, &in.DestinationID,
			&in.RemoteDir, &in.DisplayName); err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

// idList is ids as a query parameter: never NULL.
func idList(ids []string) []string {
	if ids == nil {
		return []string{}
	}
	return ids
}
