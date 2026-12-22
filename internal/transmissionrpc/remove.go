package transmissionrpc

import (
	"fmt"

	"github.com/lgldsilva/jackui/internal/downloads"
)

// DownloadRemover is the part of the downloads worker torrent-remove needs:
// tear down a deleted row's in-memory state, eviction protection and torrent.
type DownloadRemover interface {
	Remove(id int, infoHash string)
}

// SetRemover wires the downloads worker. Call right after NewHandler; nil means
// no worker runs on this node.
func (h *Handler) SetRemover(r DownloadRemover) { h.remover = r }

// MoveLister tells what the running and queued file moves of this process touch,
// whoever asked for them: most kinds leave no trace in the database.
type MoveLister interface {
	MovingPaths() []string
}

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
	}
	all, err := list(rpcCtx())
	if err != nil {
		return failResp(fmt.Sprintf(errListDownloads, err))
	}
	chosen := ids.removable(h.pickRows(all, ids, ident))
	removed, remaining, err := h.deleteRows(all, func(d downloads.Download) bool { return chosen[d.ID] })
	if deleteLocal && len(removed) > 0 {
		h.purge(removed, remaining)
	}
	if err != nil {
		return failResp(err.Error())
	}
	return successResp(nil)
}

// deleteRows deletes the chosen rows, stopping at the first error, and tells
// which went and which are left. A row goes as it was then, because the worker
// may have placed it since the listing; one somebody else removed first is in
// neither list, and its files stay.
func (h *Handler) deleteRows(all []downloads.Download, chosen func(downloads.Download) bool) (removed, remaining []downloads.Download, err error) {
	for _, d := range all {
		if err != nil || !chosen(d) {
			remaining = append(remaining, d)
			continue
		}
		var row *downloads.Download
		row, err = h.store.DeleteScoped(rpcCtx(), d.UserID, d.ID, false)
		switch {
		case err != nil:
			remaining = append(remaining, d)
		case row != nil:
			removed = append(removed, *row)
		}
	}
	return removed, remaining, err
}
