package downloads

import (
	"context"

	"github.com/anacrolix/torrent/metainfo"
)

// A removal races the init of its row in two ways. The tick may reach a row it
// listed before the removal, and an init may activate the torrent after Remove
// already dropped it: a torrent with cached metadata activates even under a
// cancelled context. Either way nobody was left to stop the torrent.

// startInit launches the init of a single-row torrent.
func (w *Worker) startInit(d Download) {
	ctx, cancel := context.WithCancel(context.Background())
	w.mu.Lock()
	if !w.startableLocked(d.ID) {
		w.mu.Unlock()
		cancel()
		return
	}
	gen := w.setPendingLocked(d.ID, d.InfoHash, cancel)
	w.mu.Unlock()
	ctx = withInitGen(ctx, gen)
	w.doneWG.Add(1)
	go w.initDownload(ctx, d)
}

// startableLocked reports whether id may still start: since the tick listed it,
// it may have been removed, or sent back to the queue to wait (worker_retry.go).
// Caller holds w.mu.
func (w *Worker) startableLocked(id int) bool {
	_, gone := w.removed[id]
	return !gone && !w.retries.waiting(id)
}

// startable filters out the rows that may no longer start.
func (w *Worker) startable(rows []Download) []Download {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]Download, 0, len(rows))
	for _, d := range rows {
		if w.startableLocked(d.ID) {
			out = append(out, d)
		}
	}
	return out
}

// releaseDeletedInit stops the torrent an init activated for rows deleted
// meanwhile, unless another row needs it or someone is watching it (the
// streamer then refuses the drop). It asks the database: a row deleted by the
// Transmission RPC or by another node never got a tombstone here. hash is the
// torrent really loaded, which for an alternative source is not the row's.
func (w *Worker) releaseDeletedInit(hash metainfo.Hash, rows ...Download) {
	gone := w.deletedRows(downloadIDs(rows))
	if len(gone) == 0 || w.hashInUse(hash, gone[0]) {
		return
	}
	d := Download{ID: gone[0], InfoHash: hash.HexString()}
	if !w.torrentUnneeded(d) {
		return
	}
	// The boot protects unfinished rows by name; that would refuse the drop.
	if t := w.loadedTorrent(hash); t != nil {
		w.releaseProtection(t.Name(), hash, d.ID)
	}
	w.dropTorrentSeed(hash)
}
