package downloads

import (
	"log"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/transfer"
)

// completionMove links the rows of one dispatched post-download move to the
// transfer job relocating their files, so deleting the rows can stop it. The
// database stays the authority on whether a row still exists; this only makes
// the stop prompt.
type completionMove struct {
	name string
	hash metainfo.Hash
	// live holds the rows not deleted since the dispatch. The move is canceled
	// when it empties: one deleted file must not stop its siblings' move.
	// Guarded by Worker.mu.
	live map[int]struct{}
	// released is set once the move gave up its claim on the cached files. Its
	// goroutine can live on for minutes (rename, re-seed), and another move
	// ending meanwhile must not leave the eviction protection to it.
	released bool
	job      *transfer.Job // nil until SubmitFor returned; guarded by Worker.mu
}

// beginMove registers a move BEFORE its rows flip to `moving`: a delete that
// lands right after the flip must already find something to cancel.
func (w *Worker) beginMove(name, infoHash string, ids ...int) *completionMove {
	mv := &completionMove{name: name, hash: parseHash(infoHash), live: make(map[int]struct{}, len(ids))}
	for _, id := range ids {
		w.markMovingDispatch(id)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.moves == nil {
		w.moves = make(map[int]*completionMove)
	}
	for _, id := range ids {
		mv.live[id] = struct{}{}
		w.moves[id] = mv
	}
	return mv
}

// releaseMoveRows takes ids out of a move without canceling it.
func (w *Worker) releaseMoveRows(mv *completionMove, ids ...int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, id := range ids {
		if w.moves[id] == mv {
			w.forgetMoveRowLocked(id)
		}
		delete(mv.live, id)
	}
}

// endMove drops a finished move's bookkeeping. Idempotent, nil-safe, and blind
// to a newer move registered for the same rows.
func (w *Worker) endMove(mv *completionMove) {
	if mv == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for id := range mv.live {
		if w.moves[id] == mv {
			w.forgetMoveRowLocked(id)
		}
	}
}

func (w *Worker) forgetMoveRowLocked(id int) {
	delete(w.moves, id)
	delete(w.movingActive, id)
	delete(w.movingSince, id)
}

// bindMoveJob attaches the submitted job, canceling it right away when every
// row was deleted while it was being submitted.
func (w *Worker) bindMoveJob(mv *completionMove, job *transfer.Job) {
	w.mu.Lock()
	mv.job = job
	abandoned := len(mv.live) == 0
	w.mu.Unlock()
	if abandoned {
		w.cancelTransfer(job)
	}
}

// cancelMoveOf stops the move of a deleted row once no other row is left in it.
// The cancel runs outside w.mu: it notifies the transfers listeners.
func (w *Worker) cancelMoveOf(id int) {
	w.mu.Lock()
	mv := w.moves[id]
	if mv == nil {
		w.mu.Unlock()
		return
	}
	w.forgetMoveRowLocked(id)
	delete(mv.live, id)
	job, abandoned := mv.job, len(mv.live) == 0
	w.mu.Unlock()
	if abandoned {
		w.cancelTransfer(job)
	}
}

func (w *Worker) cancelTransfer(job *transfer.Job) {
	if job != nil {
		w.tracker.Cancel(job.ID(), 0, true)
	}
}

// leftMove reports whether a pack member was deleted since its move started.
func (w *Worker) leftMove(mv *completionMove, id int) bool {
	if mv == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	_, live := mv.live[id]
	return !live
}

// moveReadsLocked reports whether a move of rows other than excludeID's still
// reads the torrent's cached files. Caller holds w.mu.
func (w *Worker) moveReadsLocked(name string, h metainfo.Hash, excludeID int) bool {
	own := w.moves[excludeID]
	for _, mv := range w.moves {
		if mv == own || mv.released {
			continue
		}
		if (name != "" && mv.name == name) || (h != (metainfo.Hash{}) && mv.hash == h) {
			return true
		}
	}
	return false
}

// moveHoldsLocked reports whether a move of rows other than excludeID's has yet
// to end, and so will itself re-seed or drop torrent h. Caller holds w.mu.
func (w *Worker) moveHoldsLocked(h metainfo.Hash, excludeID int) bool {
	own := w.moves[excludeID]
	for _, mv := range w.moves {
		if mv != own && h != (metainfo.Hash{}) && mv.hash == h {
			return true
		}
	}
	return false
}

// cancelDeletedMoves catches the deletes that never reach Remove: the
// Transmission RPC and a node sharing this database without running a worker.
func (w *Worker) cancelDeletedMoves() {
	w.mu.Lock()
	ids := make([]int, 0, len(w.moves))
	for id := range w.moves {
		ids = append(ids, id)
	}
	w.mu.Unlock()
	for _, id := range w.deletedRows(ids) {
		w.cancelMoveOf(id)
	}
}

// deletedRows returns which of ids no longer exist. A failed read answers
// none: the later writes are conditional on the row anyway.
func (w *Worker) deletedRows(ids []int) []int {
	if w.store == nil || len(ids) == 0 {
		return nil
	}
	present, err := w.store.ExistingIDs(w.writeCtx(), ids)
	if err != nil {
		log.Printf("downloads: check moved rows: %v", err)
		return nil
	}
	var gone []int
	for _, id := range ids {
		if !present[id] {
			gone = append(gone, id)
		}
	}
	return gone
}

func (w *Worker) rowDeleted(id int) bool { return len(w.deletedRows([]int{id})) > 0 }

// abandonMove ends the move of a deleted download silently. Whatever is already
// complete at the destination stays, as does the rest in the cache: deleting a
// row never deletes user data, and a relocated file may be the only copy.
// Remove could not drop the torrent (its files were still protected for the
// copy), so that happens here.
func (w *Worker) abandonMove(d Download, name string, job *transfer.Job) {
	w.cancelTransfer(job)
	w.releaseProtection(name, parseHash(d.InfoHash), d.ID)
	log.Printf("downloads: #%d %q deleted during its completion move; move abandoned", d.ID, name)
	w.dropDeletedTorrent(d)
}

// dropDeletedTorrent stops a deleted row's torrent unless another row needs it.
// Only the database is asked: a row tracked, resolving or moving in memory has
// one there too, and deferring to another move could leave the drop to one that
// is being abandoned as well.
func (w *Worker) dropDeletedTorrent(d Download) {
	if w.torrentUnneeded(d) {
		w.dropTorrentSeed(parseHash(d.InfoHash))
	}
}

// torrentUnneeded reports that no row other than d needs d's torrent. A failed
// read answers false: stopping someone else's transfer is worse than an idle
// handle.
func (w *Worker) torrentUnneeded(d Download) bool {
	h := parseHash(d.InfoHash)
	if h == (metainfo.Hash{}) {
		return false
	}
	needed, err := w.store.TorrentNeeded(w.writeCtx(), d.InfoHash, d.ID, w.seedsWhenDone(h))
	if err != nil {
		log.Printf("downloads: deleted #%d: check other rows: %v", d.ID, err)
		return false
	}
	return !needed
}

// seedsWhenDone reports whether a completed row keeps torrent h loaded.
func (w *Worker) seedsWhenDone(h metainfo.Hash) bool {
	return (w.matchesSeed != nil && w.matchesSeed(h)) || w.streamer.IsSeedPinned(h)
}

// survivingMovers filters out the pack members deleted during the move.
func (w *Worker) survivingMovers(movers []groupMover) []groupMover {
	ids := make([]int, 0, len(movers))
	for _, mv := range movers {
		ids = append(ids, mv.row.ID)
	}
	gone := make(map[int]bool)
	for _, id := range w.deletedRows(ids) {
		gone[id] = true
	}
	left := make([]groupMover, 0, len(movers))
	for _, mv := range movers {
		if !gone[mv.row.ID] {
			left = append(left, mv)
		}
	}
	return left
}
