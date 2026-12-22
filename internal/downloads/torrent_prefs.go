package downloads

import (
	"context"
	"strings"
)

// torrent_prefs keeps what a user asked for a torrent as a whole. The rows of
// `downloads` are its files.

// lockTorrent serializes, until the transaction ends, everything that adds or
// deletes rows of one user's torrent: deciding that a row is the first or the
// last one is only right while nobody else changes them.
func lockTorrent(ctx context.Context, x execer, userID int, infoHash string) error {
	_, err := x.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(?, ?))`, "downloads:"+strings.ToLower(infoHash), userID)
	return err
}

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
	hash := strings.ToLower(infoHash)
	_, err := x.ExecContext(ctx, `DELETE FROM torrent_prefs WHERE user_id=? AND info_hash=?
		AND NOT EXISTS (SELECT 1 FROM downloads WHERE user_id=? AND info_hash IN (?, ?))`, userID, hash, userID, hash, infoHash)
	return err
}

// sqlMoveToTop gives the torrent the place of the owner's first waiting torrent
// of the same priority and each of those the place of the next one, the last
// going to the end. The places held by other users do not change, and neither
// does the order of the torrents overtaken.
const sqlMoveToTop = `
	WITH waiting AS (
		SELECT info_hash, MIN(COALESCE(queued_since, created_at)) AS place FROM downloads
		WHERE user_id=? AND status=? AND priority=? AND archived_at IS NULL AND info_hash<>?
		GROUP BY info_hash
	), shifted AS (
		SELECT info_hash, LEAD(place, 1, CURRENT_TIMESTAMP) OVER (ORDER BY place, info_hash) AS place FROM waiting
	), overtaken AS (
		UPDATE downloads d SET queued_since=s.place FROM shifted s
		WHERE d.user_id=? AND d.status=? AND d.priority=? AND d.info_hash=s.info_hash
	)
	UPDATE downloads SET stalls=0,
		queued_since=COALESCE((SELECT MIN(place) FROM waiting) - interval '1 microsecond', CURRENT_TIMESTAMP)
	WHERE user_id=? AND status=? AND info_hash=? AND archived_at IS NULL`

// moveToTop refreshes rows, all of one torrent. One that is already running or
// finished has no place to give.
func (s *Store) moveToTop(ctx context.Context, x execer, rows []*Download) error {
	var first *Download
	for _, d := range rows {
		if d.Status == StatusQueued && !d.Archived() {
			first = d
			break
		}
	}
	if first == nil {
		return nil
	}
	user, hash, prio := first.UserID, first.InfoHash, first.Priority
	if _, err := x.ExecContext(ctx, sqlMoveToTop, user, StatusQueued, prio, hash,
		user, StatusQueued, prio, user, StatusQueued, hash); err != nil {
		return err
	}
	for i, d := range rows {
		got, err := s.getWith(ctx, x, d.UserID, d.ID)
		if err != nil {
			return err
		}
		rows[i] = got
	}
	return nil
}
