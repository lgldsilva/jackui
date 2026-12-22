package downloads

import (
	"context"
	"log"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

// diskPause is why the disk stopped a download.
type diskPause struct {
	dir    string
	reason string
}

// PauseDownloading pauses the given rows with reason in their error field. Only
// rows still `downloading` change, so a concurrent pause, removal or completion
// wins. Returns the ids it paused.
func (s *Store) PauseDownloading(ctx context.Context, ids []int, reason string) ([]int, error) {
	rows, err := s.db.QueryContext(ctx, `UPDATE downloads SET status=?, error=?
		WHERE id = ANY(?) AND status=? RETURNING id`, StatusPaused, reason, int64s(ids), StatusDownloading)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func int64s(ids []int) []int64 {
	out := make([]int64, len(ids))
	for i, id := range ids {
		out[i] = int64(id)
	}
	return out
}

// pauseForDisk pauses rows of one torrent and stops fetching for them. The
// in-memory state goes now, not on the next tick: a row resumed in between
// would otherwise keep its old target on a stopped handle.
func (w *Worker) pauseForDisk(hash metainfo.Hash, rows []Download, p diskPause) {
	if len(rows) == 0 {
		return
	}
	ids, err := w.store.PauseDownloading(w.writeCtx(), downloadIDs(rows), p.reason)
	if err != nil {
		log.Printf("downloads: pause %q (%s): %v", rows[0].Name, p.reason, err)
		return
	}
	if len(ids) == 0 {
		return
	}
	log.Printf("downloads: torrent %q paused, %d row(s): %s", rows[0].Name, len(ids), p.reason)
	w.releaseRows(hash, ids)
	w.notifyDiskPause(rows, ids, p)
}

// releaseRows forgets the rows, drops the torrent when no other row needs it
// and lowers what they alone wanted. The drop can be refused (someone watches
// it), and a surviving handle must not keep fetching for paused rows.
func (w *Worker) releaseRows(hash metainfo.Hash, ids []int) {
	var files []*torrent.File
	w.mu.Lock()
	for _, id := range ids {
		if cancel := w.pending[id]; cancel != nil {
			cancel()
			if f := w.pendingWant[id]; f != nil {
				files = append(files, f)
			}
			w.clearPendingLocked(id)
		}
		if td := w.tracked[id]; td != nil {
			if td.file != nil {
				files = append(files, td.file)
			}
			delete(w.tracked, id)
			w.unregisterLocked(td)
		}
		delete(w.retries, id)
	}
	w.mu.Unlock()
	inUse := w.hashInUse(hash, -1)
	if t := w.loadedTorrent(hash); t != nil && !inUse {
		// A whole-torrent row raises PIECE priorities, and a priority label
		// then raises every file: undo both.
		t.CancelPieces(0, t.NumPieces())
		w.streamer.SetWholeWanted(hash, false)
		files = t.Files()
	}
	w.reconcileFilePriorities(hash, files)
	if !inUse {
		w.dropTorrent(hash)
	}
}

// loadedTorrent is the live handle of hash with its metadata, or nil.
func (w *Worker) loadedTorrent(hash metainfo.Hash) *torrent.Torrent {
	c := w.streamer.Client()
	if c == nil {
		return nil
	}
	t, ok := c.Torrent(hash)
	if !ok || t.Info() == nil {
		return nil
	}
	return t
}

// notifyDiskPause tells each owner of a paused row, once.
func (w *Worker) notifyDiskPause(rows []Download, ids []int, p diskPause) {
	paused := make(map[int]bool, len(ids))
	for _, id := range ids {
		paused[id] = true
	}
	for _, d := range rows {
		if paused[d.ID] && w.space.shouldNotify(d.UserID, p.dir, time.Now()) {
			go w.sendNtfy(context.Background(), "Download paused: "+d.Name, p.reason, "warning,torrent")
		}
	}
}
