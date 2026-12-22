package transmissionrpc

import (
	"errors"
	"log"
	"strings"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// dropWait bounds how long a request waits for a download that was starting when
// its row went: the init gives up its protection of the torrent within moments.
const dropWait = 2 * time.Second

// purge stops the torrents of rows already deleted and removes their files,
// except what remaining (every other row, of any user), a live torrent or a
// publication uses. It looks once, within the request: whatever is in use then,
// or written later, stays on disk, because nothing would prove afterwards that
// the files are still the removed download's.
func (h *Handler) purge(rows, remaining []downloads.Download) {
	refs := h.newDataRefs(remaining)
	h.stopTorrents(rows, refs)
	for _, d := range rows {
		n, err := h.removeData(d, refs)
		if n > 0 {
			log.Printf("transmission-rpc: delete-local-data: removed %d files of %q (download %d)", n, d.Name, d.ID)
		}
		if err != nil {
			log.Printf("transmission-rpc: delete-local-data: kept files of %q (download %d): %v", d.FilePath, d.ID, err)
		}
	}
}

// stopTorrents drops the torrents no remaining row uses. The worker goes first:
// it holds the init, the move and the protection that make DropSeed refuse. For
// a torrent still in use its next tick releases the removed row instead, because
// Remove would drop a torrent it does not track (another user's seed).
func (h *Handler) stopTorrents(rows []downloads.Download, refs *dataRefs) {
	drop := make(map[metainfo.Hash]bool)
	for _, d := range rows {
		if refs.hashes[strings.ToLower(d.InfoHash)] {
			continue
		}
		if h.remover != nil {
			h.remover.Remove(d.ID, d.InfoHash)
		}
		if hash, err := hashFromDownload(d); err == nil {
			drop[hash] = true
		}
	}
	if h.streamer == nil {
		return
	}
	deadline := time.Now().Add(dropWait)
	for hash := range drop {
		// DropSeed (not Drop): an *arr removal is explicit and the row is gone —
		// the persisted auto-seed must die with it, or resumeSeeding resurrects
		// the torrent on the next boot. A refusal shows as errLive afterwards.
		for errors.Is(h.streamer.DropSeed(hash), streamer.ErrTorrentDownloadProtected) && h.remover != nil && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
	}
}
