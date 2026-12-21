package handlers

import (
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// Adapters wiring the manager file listing onto the live streamer, the
// publication pipeline and the standard hidden curtain — the glue routes.go
// needs without reaching into unexported handler internals.

// ManagerStreamerSources adapts the live streamer for the manager listing:
// the favourites listing (nil when the streamer has no favourites store) and
// the live-metadata source. Metadata reads use GetUntouched — a MONITORING
// read that must not refresh the torrent's last access and pin it against
// the idle reaper the way a player poll does.
func ManagerStreamerSources(s *streamer.Streamer) (ManagerFavoriteRows, ManagerTorrentMeta) {
	if s == nil || s.Favorites() == nil {
		return nil, managerStreamerMeta{s}
	}
	return s.Favorites(), managerStreamerMeta{s}
}

// managerStreamerMeta resolves live torrent metadata by info hash.
type managerStreamerMeta struct{ s *streamer.Streamer }

func (m managerStreamerMeta) Info(infoHash string) (*streamer.TorrentInfo, bool) {
	if m.s == nil {
		return nil, false
	}
	h, err := parseHash(infoHash)
	if err != nil {
		return nil, false
	}
	info, err := m.s.GetUntouched(h)
	if err != nil || info == nil {
		return nil, false
	}
	// GetUntouched's snapshot carries no status (only ActiveList fills it);
	// StatusUntouched derives the same labels without touching activity.
	if status, ok := m.s.StatusUntouched(h); ok {
		info.Status = status
	}
	return info, true
}

// ManagerHiddenCurtain returns the hidden-curtain hook for the manager's
// local rows: the same curtain GET /api/downloads honours (favourite hidden
// folders by hash/name plus hidden local paths), scoped to the requesting
// user.
func ManagerHiddenCurtain(s *streamer.Streamer, b *local.Browser, authStore *auth.Store) func(*gin.Context, int) hiddenDownloadFilter {
	return func(c *gin.Context, userID int) hiddenDownloadFilter {
		return buildHiddenDownloadFilter(c, s, b, authStore, userID, false)
	}
}
