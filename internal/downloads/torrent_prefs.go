package downloads

import (
	"context"
	"strings"
)

// torrent_prefs keeps what a user asked for a torrent as a whole. The rows of
// `downloads` are its files.

// savePrefs stores the preferences p names; fresh drops what an earlier
// download of the torrent left behind (an older release deletes rows only).
func savePrefs(ctx context.Context, x execer, p AddParams, fresh bool) error {
	hash := strings.ToLower(p.InfoHash)
	if fresh {
		if _, err := x.ExecContext(ctx, `DELETE FROM torrent_prefs WHERE user_id=? AND info_hash=?`, p.UserID, hash); err != nil {
			return err
		}
	}
	if p.DownLimit == nil && p.UpLimit == nil {
		return nil
	}
	_, err := x.ExecContext(ctx, `INSERT INTO torrent_prefs AS t (user_id, info_hash, down_limit, up_limit) VALUES (?, ?, ?, ?)
		ON CONFLICT (user_id, info_hash) DO UPDATE SET
			down_limit = COALESCE(EXCLUDED.down_limit, t.down_limit), up_limit = COALESCE(EXCLUDED.up_limit, t.up_limit)`,
		p.UserID, hash, p.DownLimit, p.UpLimit)
	return err
}

// dropUnusedPrefs forgets the preferences once no row of the torrent is left.
func dropUnusedPrefs(ctx context.Context, x execer, userID int, infoHash string) error {
	lower, upper := hashSpellings(infoHash)
	_, err := x.ExecContext(ctx, `DELETE FROM torrent_prefs WHERE user_id=? AND info_hash=?
		AND NOT EXISTS (SELECT 1 FROM downloads WHERE user_id=? AND info_hash IN (?, ?))`, userID, lower, userID, lower, upper)
	return err
}
