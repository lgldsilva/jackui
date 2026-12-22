package streamer

import "context"

// GetHealths is GetHealth for many torrents in one query; one never probed is
// absent.
func (m *MetadataCache) GetHealths(ctx context.Context, hashes []string) (map[string]CachedHealth, error) {
	out := map[string]CachedHealth{}
	if m == nil || len(hashes) == 0 {
		return out, nil
	}
	rows, err := m.db.QueryContext(ctx, `SELECT info_hash, health_seeders, health_peers, health_checked_at
		FROM metadata WHERE info_hash = ANY(?::text[]) AND health_checked_at IS NOT NULL`, hashes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var hash string
		var h CachedHealth
		if err := rows.Scan(&hash, &h.Seeders, &h.Peers, &h.CheckedAt); err != nil {
			return nil, err
		}
		h.Available = h.Seeders > 0 || h.Peers > 0
		out[hash] = h
	}
	return out, rows.Err()
}
