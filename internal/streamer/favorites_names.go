package streamer

import "context"

// Names returns every favorited on-disk name (by any user) as a set, for
// callers that classify many cache entries at once.
func (f *FavoritesStore) Names(ctx context.Context) (map[string]bool, error) {
	names := make(map[string]bool)
	if f == nil {
		return names, nil
	}
	rows, err := f.db.QueryContext(ctx, `SELECT name, COALESCE(info_hash, ''), COALESCE(magnet, '') FROM favorites`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name, hash, magnet string
		if err := rows.Scan(&name, &hash, &magnet); err != nil {
			return nil, err
		}
		names[name] = true
		if plain := plainName(name, favoriteHash(hash, magnet)); plain != "" {
			names[plain] = true
		}
	}
	return names, rows.Err()
}
