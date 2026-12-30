package transmissionrpc

import (
	"fmt"
	"log"

	"github.com/lgldsilva/jackui/internal/downloadpurge"
	"github.com/lgldsilva/jackui/internal/downloads"
)

// DownloadRemover is the part of the downloads worker torrent-remove needs.
type DownloadRemover = downloadpurge.Remover

// SetRemover wires the downloads worker. Call right after NewHandler; nil means
// no worker runs on this node.
func (h *Handler) SetRemover(r DownloadRemover) { h.remover = r }

// MoveLister tells what the file moves of this process touch.
type MoveLister = downloadpurge.MoveLister

// SetMoves wires the file transfers. Call right after NewHandler; nil means none run.
func (h *Handler) SetMoves(m MoveLister) { h.moves = m }

// ─── torrent-remove ────────────────────────────────────────────────────────

func (h *Handler) methodTorrentRemove(args map[string]interface{}, ident rpcIdentity) rpcResponse {
	ids := parseIDs(args["ids"])
	if !ids.explicit() {
		return failResp("missing 'ids' argument")
	}
	if h.store == nil {
		return successResp(nil)
	}
	deleteLocal, _ := args["delete-local-data"].(bool)
	list := h.store.ListAll
	if deleteLocal {
		// What remains decides which files go, so every row must be readable
		// before the first one is deleted.
		list = h.store.ListAllStrict
		defer downloadpurge.HoldCopies()()
	}
	all, err := list(rpcCtx())
	if err != nil {
		return failResp(fmt.Sprintf(errListDownloads, err))
	}
	chosen := ids.removable(h.pickRows(all, ids, ident))
	purger := h.purger()
	removed, remaining, err := purger.DeleteSelected(all, func(d downloads.Download) bool { return chosen[d.ID] }, ids.rows)
	if deleteLocal && len(removed) > 0 {
		logPurge(purger.Purge(removed, remaining))
	}
	if err != nil {
		return failResp(err.Error())
	}
	return successResp(nil)
}

func (h *Handler) purger() *downloadpurge.Purger {
	return downloadpurge.New(downloadpurge.Config{
		Store: h.store, Streamer: h.streamer, DataDir: h.dataDir, DownloadDir: h.downloadDir, SharedDir: h.sharedDir,
		PerUser: h.authStore != nil, Remover: h.remover, Moves: h.moves,
	})
}

func logPurge(results []downloadpurge.Result) {
	for _, r := range results {
		if r.Deleted > 0 {
			log.Printf("transmission-rpc: delete-local-data: removed %d files of %q (download %d)", r.Deleted, r.Row.Name, r.Row.ID)
		}
		if r.Err != nil {
			log.Printf("transmission-rpc: delete-local-data: kept files of %q (download %d): %v", r.Row.FilePath, r.Row.ID, r.Err)
		}
	}
}
