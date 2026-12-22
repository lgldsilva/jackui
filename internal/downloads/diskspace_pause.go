package downloads

import (
	"context"
	"log"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// PauseDownloading pauses the given rows with reason in their error field. Only
// rows still `downloading` change, so a concurrent pause, removal or completion
// wins. Returns the ids it paused.
func (s *Store) PauseDownloading(ctx context.Context, ids []int, reason string) ([]int, error) {
	rows, err := s.db.QueryContext(ctx, `UPDATE downloads SET status=?, error=?
		WHERE id IN (SELECT id FROM downloads WHERE id = ANY(?) AND status=? ORDER BY id FOR UPDATE) RETURNING id`, StatusPaused, reason, int64s(ids), StatusDownloading)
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

// onWriteFault pauses every download the failed handle serves, whoever owns it:
// they share it, and it can no longer write.
func (w *Worker) onWriteFault(f streamer.WriteFault) {
	select {
	case <-w.stop:
		return
	default:
	}
	active, err := w.store.ListActive(w.readCtx())
	if err != nil {
		log.Printf("downloads: write fault on %q: list active: %v", f.Name, err)
		return // the streamer retries later, and a new failure reports again
	}
	served := w.rowsServedBy(f)
	var rows []Download
	for _, d := range active {
		if served[d.ID] {
			rows = append(rows, d)
		}
	}
	need := func(rows []Download) int64 { return handleMissing(f.Torrent, rows) }
	if ids := w.pauseForDisk(rows, w.faultPause(f), need); len(ids) > 0 {
		w.releaseRows(f.Hash, ids)
	}
}

// rowsServedBy returns the ids being downloaded through the failed handle. The
// row's own info hash cannot tell: an alternative source has another one, and a
// torrent dropped and added again keeps the hash on a healthy new handle.
func (w *Worker) rowsServedBy(f streamer.WriteFault) map[int]bool {
	out := map[int]bool{}
	if c := w.streamer.Client(); c != nil { // nil in unit tests only
		if t, ok := c.Torrent(f.Hash); !ok || t != f.Torrent {
			return out // dropped meanwhile: the rows start over on a new handle
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for id, td := range w.tracked {
		if td.torrent == f.Torrent && td.hash == f.Hash {
			out[id] = true
		}
	}
	for id, h := range w.pendingHash {
		if h == f.Hash {
			out[id] = true
		}
	}
	return out
}

// handleMissing is what t still lacks for rows.
func handleMissing(t *torrent.Torrent, rows []Download) int64 {
	if t == nil || t.Info() == nil {
		return 0
	}
	for _, d := range rows {
		if d.IsWholeTorrent() {
			return t.Length() - t.BytesCompleted()
		}
	}
	return fileTarget(t.InfoHash(), rows, memberFiles(rows, t.Files())).missing
}

// pauseForDisk pauses rows, each with a reason its owner may read, sends one
// notification and returns the ids it paused.
func (w *Worker) pauseForDisk(rows []Download, p diskPause, need func([]Download) int64) []int {
	type account struct {
		user int
		dir  string
	}
	groups := map[account][]Download{}
	for _, d := range rows {
		k := account{d.UserID, w.writeDir(d)}
		groups[k] = append(groups[k], d)
	}
	var paused []int
	for k, g := range groups {
		dir := ""
		if k.dir == p.dir {
			dir = p.dir
		}
		reason := p.reason(dir, need(g))
		ids, err := w.store.PauseDownloading(w.writeCtx(), downloadIDs(g), reason)
		if err != nil {
			log.Printf("downloads: pause %q (%s): %v", g[0].Name, reason, err)
			continue
		}
		if len(ids) > 0 {
			log.Printf("downloads: torrent %q paused, %d row(s): %s", g[0].Name, len(ids), reason)
			paused = append(paused, ids...)
		}
	}
	// One topic serves every account, so the text names no folder.
	if len(paused) > 0 && w.space.shouldNotify(p.dir, time.Now()) {
		go w.sendNtfy(context.Background(), "Download paused: "+rows[0].Name, p.reason("", 0), "warning,torrent")
	}
	return paused
}

// forgetRows clears the rows' in-memory state now, not on the next tick: a row
// resumed in between would otherwise keep its old target. It returns the files
// they had marked wanted.
func (w *Worker) forgetRows(ids []int) []*torrent.File {
	var files []*torrent.File
	w.mu.Lock()
	defer w.mu.Unlock()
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
		w.retries.forget(id)
	}
	return files
}

// releaseRows forgets the rows, drops the torrent when no other row needs it
// and lowers what they alone wanted. The drop can be refused (someone watches
// it), and a surviving handle must not keep fetching for paused rows.
func (w *Worker) releaseRows(hash metainfo.Hash, ids []int) {
	files := w.forgetRows(ids)
	// prioMu covers the check too: a whole-torrent init (startWhole) that began
	// after it must not have its pieces cancelled.
	w.prioMu.Lock()
	inUse := w.hashInUse(hash, -1)
	if t := w.loadedTorrent(hash); t != nil && !inUse {
		// A whole-torrent row raises PIECE priorities, and a priority label
		// then raises every file: undo both.
		t.CancelPieces(0, t.NumPieces())
		w.streamer.SetWholeWanted(hash, false)
		files = t.Files()
	}
	w.prioMu.Unlock()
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
