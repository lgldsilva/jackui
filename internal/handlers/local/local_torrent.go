package local

import (
	"context"
	"log"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloadpurge"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// linkedPurge is what a local delete needs to tear down the torrents of the
// deleted path. by is the user who asked for the delete.
type linkedPurge struct {
	dls *downloads.Store
	s   *streamer.Streamer
	by  int
}

func newLinkedPurge(c *gin.Context, dls *downloads.Store, s *streamer.Streamer) linkedPurge {
	by, _, _ := auth.UserIDFromCtx(c)
	return linkedPurge{dls: dls, s: s, by: by}
}

// run drops each linked torrent, wipes its piece cache, clears the caller's own
// favorite of it, and removes the download row. Returns how many rows were
// removed. Best-effort — a failure on one step doesn't abort the others.
func (p linkedPurge) run(linked []downloads.Download) int {
	removed := 0
	// The file is already gone when this runs, so the row/favourite teardown must
	// not be cut short by the caller's request ending.
	ctx, cancel := postOpCtx()
	defer cancel()
	for _, d := range linked {
		dropTorrentFromStreamer(ctx, p.s, d, p.by)
		if err := p.dls.Delete(ctx, d.UserID, d.ID); err == nil {
			removed++
		}
	}
	return removed
}

// dropTorrentFromStreamer tears down a single torrent's streamer-side state:
// drops the active torrent, wipes its piece cache, and clears the favorite
// user by has of it: favorites are personal, so everyone else's stay, even the
// download owner's when an admin deletes the file.
// Best-effort — each step is independent.
func dropTorrentFromStreamer(ctx context.Context, s *streamer.Streamer, d downloads.Download, by int) {
	if s == nil {
		return
	}
	if d.InfoHash != "" {
		var h metainfo.Hash
		if err := h.FromHexString(d.InfoHash); err == nil {
			s.Drop(h)
		}
	}
	if d.Name == "" {
		return
	}
	_ = s.ClearEntry(d.Name) // wipe pieces from the cache (DataDir/<name>)
	if favs := s.Favorites(); favs != nil {
		_ = favs.RemoveTorrent(ctx, d.Name, d.InfoHash, by)
	}
}

// forgetTorrent takes the caller's favorite of a deleted copy's torrent, unless
// somebody still has a download of it. What the cache has under its name is left to
// eviction: it may be another torrent's unfinished download.
func (p linkedPurge) forgetTorrent(gone downloadpurge.CopyRemoval) {
	if gone.Row == nil || !gone.Last || p.s == nil || gone.Row.Name == "" {
		return
	}
	ctx, cancel := postOpCtx()
	defer cancel()
	if favs := p.s.Favorites(); favs != nil {
		if err := favs.RemoveTorrent(ctx, gone.Row.Name, gone.Row.InfoHash, p.by); err != nil {
			log.Printf("local: the favorite of the deleted duplicate %q is left: %v", gone.Row.Name, err)
		}
	}
}

// relinkMovedTorrents keeps the torrent↔file link intact after a local file or
// folder is moved/renamed (promote, reclassify or move-between-mounts). For every
// download whose on-disk path sat under oldAbs it rewrites file_path to the new
// location — so the FilePathResolver (and thus the next play) resolves the file
// where it now lives — and drops the active torrent so the streamer re-resolves +
// re-verifies pieces at the new path on the next access (~free when the file is
// already complete), instead of holding a stale descriptor on the old path. The
// piece cache and the favorite (both keyed by torrent name, not file_path) are
// left untouched. One statement for all rows: they wait for a removal once.
func relinkMovedTorrents(dls *downloads.Store, s *streamer.Streamer, oldAbs, newAbs string) int {
	if dls == nil {
		return 0
	}
	// Runs AFTER the file move (irreversible): detached so a hung-up client cannot
	// leave rows pointing at the old location, and patient, see AfterMoveCtx.
	ctx, cancel := httpshared.AfterMoveCtx()
	defer cancel()
	moved, err := dls.Repath(ctx, oldAbs, newAbs)
	if err != nil {
		log.Printf("local: the downloads under %q still point there, their files are now at %q: %v", oldAbs, newAbs, err)
		return 0
	}
	for _, d := range moved {
		if s != nil && d.InfoHash != "" {
			var h metainfo.Hash
			if err := h.FromHexString(d.InfoHash); err == nil {
				s.Drop(h)
			}
		}
	}
	return len(moved)
}

// postOpCtx is the ctx for database follow-ups of a filesystem change that has
// already happened (a delete): detached from any request and bounded.
func postOpCtx() (context.Context, context.CancelFunc) {
	return httpshared.DetachedCtx(context.Background())
}
