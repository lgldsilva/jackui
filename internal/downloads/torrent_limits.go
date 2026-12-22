package downloads

import (
	"context"
	"strings"
)

// The limits of a torrent are asked for per user, but its peers are shared by
// everyone who has it: nobody may slow down a torrent for somebody else.

// EffectiveLimits returns the rate limits, in bytes per second, of a torrent as
// a whole: the highest any of its users asked for, or 0 (none) as soon as one
// of them asked for no limit or for nothing. A user whose rows are all archived
// does not count, as nothing runs for them.
func (s *Store) EffectiveLimits(ctx context.Context, infoHash string) (down, up int64, err error) {
	hash := strings.ToLower(infoHash)
	err = s.db.QueryRowContext(ctx, `
		SELECT COALESCE(CASE WHEN bool_and(COALESCE(p.down_limit, 0) > 0) THEN MAX(p.down_limit) END, 0),
		       COALESCE(CASE WHEN bool_and(COALESCE(p.up_limit, 0) > 0) THEN MAX(p.up_limit) END, 0)
		FROM (SELECT DISTINCT user_id FROM downloads WHERE info_hash IN (?, ?) AND archived_at IS NULL) o
		LEFT JOIN torrent_prefs p ON p.user_id = o.user_id AND p.info_hash = ?`,
		hash, strings.ToUpper(hash), hash).Scan(&down, &up)
	return down, up, err
}

// OnLimitsChange registers what to call, after the commit, when the effective
// limits of a torrent may have changed. Call it before the store is in use.
func (s *Store) OnLimitsChange(hook func(infoHash string)) { s.limitsHook = hook }

func (s *Store) limitsChanged(infoHash string) {
	if s.limitsHook != nil {
		s.limitsHook(infoHash)
	}
}
