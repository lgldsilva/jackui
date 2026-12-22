package downloads

import (
	"context"
	"strings"
)

// sqlTorrentRowIDs: %s is the list of placeholders of the requested ids. A row
// that seeds a Drive publication belongs to that publication, so it joins only
// when it was asked for.
const sqlTorrentRowIDs = `WITH asked AS (
	SELECT id, lower(info_hash) AS hash, archived_at IS NOT NULL AS archived FROM downloads WHERE user_id = ? AND id IN (%s)
), torrents AS (
	SELECT hash, upper(hash) AS old_hash, bool_or(archived) AS archived FROM asked WHERE hash <> '' GROUP BY hash
)
SELECT id FROM asked UNION
SELECT d.id FROM downloads d JOIN torrents t ON d.info_hash IN (t.hash, t.old_hash)
WHERE d.user_id = ? AND NOT d.keep_seeding AND (d.archived_at IS NULL OR t.archived) ORDER BY id`

// TorrentRowIDs widens ids to every row userID has of the same torrents, whatever
// its status. Archived rows join only when the row asked for is archived too: from
// the other lists nobody sees them. Ids that are not userID's are left out.
func (s *Store) TorrentRowIDs(ctx context.Context, userID int, ids []int) ([]int, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := []any{userID}
	for _, id := range ids {
		args = append(args, id)
	}
	args = append(args, userID)
	list := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	rows, err := s.db.QueryContext(ctx, strings.Replace(sqlTorrentRowIDs, "%s", list, 1), args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
