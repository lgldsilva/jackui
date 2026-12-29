package handlers

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"sync"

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

// ManagerKnown answers names and files of torrents that need not be live: from
// the shared metadata table, else from the .torrent cached on this node, all
// there is of a torrent that was only ever published to Drive.
func ManagerKnown(s *streamer.Streamer) ManagerKnownTorrents {
	if s == nil {
		return nil
	}
	return &managerKnown{s: s, names: map[string]string{}}
}

type managerKnown struct {
	s  *streamer.Streamer
	mu sync.Mutex
	// names remembers those read from a .torrent (a hash never changes name):
	// the listing is polled.
	names map[string]string
}

// Names leaves out a torrent that is not on record. One whose .torrent is there
// but cannot be read has the name "".
func (k *managerKnown) Names(ctx context.Context, hashes []string) (map[string]string, error) {
	out, err := k.s.MetadataCache().Names(ctx, hashes)
	if err != nil {
		return nil, err
	}
	for _, hash := range hashes {
		if _, ok := out[hash]; ok {
			continue
		}
		if name := k.cachedName(hash); name != "" || k.unreadable(hash) {
			out[hash] = name
		}
	}
	return out, nil
}

func (k *managerKnown) cachedName(hash string) string {
	k.mu.Lock()
	name := k.names[hash]
	k.mu.Unlock()
	if name != "" {
		return name
	}
	meta := k.cachedMeta(hash)
	if meta == nil {
		return ""
	}
	k.mu.Lock()
	k.names[hash] = meta.Name
	k.mu.Unlock()
	return meta.Name
}

// unreadable reports whether hash has a .torrent on this node that gives no
// layout, as opposed to having none.
func (k *managerKnown) unreadable(hash string) bool {
	h, err := parseHash(hash)
	if err != nil {
		return false
	}
	_, err = os.Stat(k.s.MetainfoPath(h))
	return !errors.Is(err, fs.ErrNotExist)
}

func (k *managerKnown) GetBatch(ctx context.Context, hashes []string) map[string]*streamer.CachedMeta {
	out := k.s.MetadataCache().GetBatch(ctx, hashes)
	for _, hash := range hashes {
		if out[hash] != nil {
			continue
		}
		if meta := k.cachedMeta(hash); meta != nil {
			out[hash] = meta
		}
	}
	return out
}

// cachedMeta reads the .torrent cached on this node; nil when there is none.
func (k *managerKnown) cachedMeta(hash string) *streamer.CachedMeta {
	h, err := parseHash(hash)
	if err != nil {
		return nil
	}
	layout, ok := k.s.MetainfoLayout(h)
	if !ok {
		return nil
	}
	meta := &streamer.CachedMeta{InfoHash: hash, Name: layout.Name, Files: make([]streamer.CachedFile, len(layout.Files))}
	for i, f := range layout.Files {
		meta.Files[i] = streamer.CachedFile{Index: i, Path: f.Path, Size: f.Length}
	}
	return meta
}

// ManagerHiddenCurtain returns the hidden-curtain hook for the manager's
// local rows: the same curtain GET /api/downloads honours (favourite hidden
// folders by hash/name plus hidden local paths), scoped to the requesting
// user.
func ManagerHiddenCurtain(s *streamer.Streamer, b *local.Browser, authStore *auth.Store) func(*gin.Context, int) (hiddenDownloadFilter, error) {
	return func(c *gin.Context, userID int) (hiddenDownloadFilter, error) {
		return buildHiddenDownloadFilter(c, s, b, authStore, userID, false)
	}
}
