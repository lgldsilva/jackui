package access

import (
	"context"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
)

// Whatever is active in the torrent client was added by someone, and the
// playback routes serve it to whoever names its hash. An account that may add
// torrents could add it too, so nothing is hidden from it. One that may not
// (a guest, a user with "stream" taken away) reaches only into what it
// already holds: its library and its own downloads. Favorites are bookmarks —
// they do not count. Neither does the row that seeds a Drive publication
// (keep_seeding): the reconciler wrote it, and the publication only asked
// about Drive.

// localPrefix marks a library id of a local file. Those are not torrents and
// are guarded by the mount and folder rules.
const localPrefix = "local-"

// torrentOf names the torrent a playback or export request reaches into, ""
// when it names none.
func torrentOf(c *gin.Context, route, key string) string {
	if key != Play && key != Export {
		return ""
	}
	switch {
	case strings.HasPrefix(route, "/api/preview/"):
		return c.Query("hash")
	case strings.HasPrefix(route, "/api/stream/"), strings.HasPrefix(route, "/api/subtitles/auto/"):
		return c.Param("hash")
	}
	return ""
}

func (s *Service) torrentPermitted(ctx context.Context, uid int, perms map[string]bool, hash string) bool {
	if hash == "" || perms[Stream] || strings.HasPrefix(hash, localPrefix) {
		return true
	}
	var held bool
	err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM library WHERE user_id=$1 AND lower(info_hash)=$2)
		OR EXISTS(SELECT 1 FROM downloads WHERE user_id=$1 AND lower(info_hash)=$2 AND NOT keep_seeding)`, uid, strings.ToLower(hash)).Scan(&held)
	return err == nil && held
}

// requestScope is the caller and its permissions as Enforce left them; ok is
// false when the policy is off for this request (nothing is refused then).
func requestScope(c *gin.Context) (s *Service, uid int, perms map[string]bool, ok bool) {
	if s = FromContext(c); s == nil {
		return nil, 0, nil, false
	}
	claims, found := auth.ClaimsFromCtx(c)
	if !found {
		return s, -1, nil, true // nobody: holds nothing
	}
	granted, _ := c.Get(ctxPermissions)
	perms, _ = granted.(map[string]bool)
	return s, claims.UserID, perms, true
}

// TorrentAllowed answers for a handler that finds the hash in the body.
func TorrentAllowed(c *gin.Context, hash string) bool {
	s, uid, perms, ok := requestScope(c)
	return !ok || s.torrentPermitted(c.Request.Context(), uid, perms, hash)
}

// TorrentFilter answers for a whole batch with one read of the collection.
func TorrentFilter(c *gin.Context) func(hash string) bool {
	s, uid, perms, ok := requestScope(c)
	if !ok || perms[Stream] {
		return func(string) bool { return true }
	}
	held := s.heldTorrents(c.Request.Context(), uid)
	return func(hash string) bool {
		return strings.HasPrefix(hash, localPrefix) || held[strings.ToLower(hash)]
	}
}

// heldTorrents is the account's collection; a failed read holds nothing.
func (s *Service) heldTorrents(ctx context.Context, uid int) map[string]bool {
	held := map[string]bool{}
	rows, err := s.DB.QueryContext(ctx, `SELECT lower(info_hash) FROM library WHERE user_id=$1
		UNION SELECT lower(info_hash) FROM downloads WHERE user_id=$1 AND NOT keep_seeding`, uid)
	if err != nil {
		return held
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var hash string
		if rows.Scan(&hash) != nil {
			return map[string]bool{}
		}
		held[hash] = true
	}
	if rows.Err() != nil {
		return map[string]bool{}
	}
	return held
}
