package downloads

import (
	"log"
	"strings"
	"sync/atomic"

	"github.com/anacrolix/torrent/metainfo"
)

const (
	// archiveSweepTicks is the archive sweep cadence in ticks (default 2s
	// interval → every 30s). The first tick sweeps too.
	archiveSweepTicks = 15
	// heldRecheckSweeps: every this many sweeps the "held by a live row"
	// memo is dropped, so a torrent whose live row went away meanwhile is
	// examined again (≈5 min).
	heldRecheckSweeps = 10
)

// archiveState is the worker's archive bookkeeping. The maps are guarded by
// Worker.mu; sweeping by itself.
type archiveState struct {
	// quiesced: archived rows whose torrent this process already dealt with.
	quiesced map[int]struct{}
	// quiet: torrents stopped for archived rows (no live row needs them), so
	// archiving one more file of the same pack costs no DB read or drop
	// while the torrent stays unloaded.
	quiet map[metainfo.Hash]struct{}
	// held: torrents a live row (or a tracked sibling file) legitimately
	// keeps loaded; being loaded is then no reason to re-examine them.
	held map[metainfo.Hash]struct{}
	// demoted: names whose keep-alive registration an archive turned into a
	// retention for the inactive rows still holding them (a paused sibling);
	// the sweep keeps them retained while such a row needs its data.
	demoted  map[string]struct{}
	ticks    int
	sweeps   int
	sweeping atomic.Bool
}

func newArchiveState() archiveState {
	return archiveState{
		quiesced: make(map[int]struct{}),
		quiet:    make(map[metainfo.Hash]struct{}),
		held:     make(map[metainfo.Hash]struct{}),
		demoted:  make(map[string]struct{}),
	}
}

// maybeSweepArchived starts sweepArchived every archiveSweepTicks ticks, off
// the tick goroutine (the first sweep after a boot may stop many torrents)
// and never two at once.
func (w *Worker) maybeSweepArchived() {
	w.mu.Lock()
	due := w.arch.ticks%archiveSweepTicks == 0
	w.arch.ticks++
	w.mu.Unlock()
	if !due || !w.arch.sweeping.CompareAndSwap(false, true) {
		return
	}
	w.doneWG.Add(1)
	go func() {
		defer w.doneWG.Done()
		defer w.arch.sweeping.Store(false)
		w.sweepArchived()
	}()
}

// sweepArchived re-derives the archived rows' runtime state from the DB (see
// the model in worker_archive.go), one torrent at a time: the retained data
// set, a quiesce of every torrent with an archived row not yet dealt with or
// loaded again (unless a live row holds it), and the resume of rows that
// were unarchived where no worker runs (edge node, Drive publication).
func (w *Worker) sweepArchived() {
	if w.store == nil || w.streamer == nil {
		return
	}
	w.archiveMu.Lock()
	defer w.archiveMu.Unlock()
	rows, err := w.store.ListArchivedBrief(w.readCtx())
	if err != nil {
		log.Printf("downloads: archive sweep list failed: %v", err)
		return
	}
	w.startSweep()
	for _, group := range groupArchivedByHash(rows) {
		if w.groupNeedsQuiesce(group) {
			w.quiesceGroup(group)
		}
	}
	// After the quiesce: it may demote a sibling's protection to a retention.
	w.streamer.SetRetainedFiles(w.retainedNames(rows))
	w.resumeUnarchived(rows)
}

// startSweep counts the sweep and periodically forgets the held memo.
func (w *Worker) startSweep() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.arch.sweeps++
	if w.arch.sweeps%heldRecheckSweeps == 0 {
		w.arch.held = make(map[metainfo.Hash]struct{})
	}
}

// groupArchivedByHash splits the archived rows (sorted by hash) into one
// group per torrent, leaving out moving rows (their move owns them). Rows
// without a usable hash form groups of their own.
func groupArchivedByHash(rows []Download) [][]Download {
	var out [][]Download
	for _, d := range rows {
		if d.Status == StatusMoving {
			continue
		}
		n := len(out)
		if n > 0 && d.InfoHash != "" && strings.EqualFold(out[n-1][0].InfoHash, d.InfoHash) {
			out[n-1] = append(out[n-1], d)
			continue
		}
		out = append(out, []Download{d})
	}
	return out
}

// groupNeedsQuiesce: some row of the torrent was never dealt with in this
// process, or the torrent is loaded again and no live row holds it.
func (w *Worker) groupNeedsQuiesce(group []Download) bool {
	h := parseHash(group[0].InfoHash)
	w.mu.Lock()
	_, held := w.arch.held[h]
	for _, d := range group {
		if _, done := w.arch.quiesced[d.ID]; !done {
			w.mu.Unlock()
			return true
		}
	}
	w.mu.Unlock()
	return !held && w.loaded(h)
}

// loaded reports whether torrent h is in the client (false without a seam
// or for a zero hash).
func (w *Worker) loaded(h metainfo.Hash) bool {
	return h != (metainfo.Hash{}) && w.hashLoaded != nil && w.hashLoaded(h)
}

// retainedNames is the retained data set: archived rows with data in the
// cache, plus demoted names an inactive live row still needs.
func (w *Worker) retainedNames(rows []Download) []string {
	names := make([]string, 0, len(rows))
	for _, d := range rows {
		if archivedRetention(d, w.downloadDir) {
			names = append(names, d.Name)
		}
	}
	return append(names, w.demotedStillNeeded()...)
}

// demotedStillNeeded returns the demoted names some non-archived row still
// needs the data of (not failed; a completed one only while its file stays
// in the cache), forgetting the others.
func (w *Worker) demotedStillNeeded() []string {
	w.mu.Lock()
	names := make([]string, 0, len(w.arch.demoted))
	for n := range w.arch.demoted {
		names = append(names, n)
	}
	w.mu.Unlock()
	var keep []string
	for _, n := range names {
		statuses, err := w.store.LiveStatusesNamed(w.readCtx(), n)
		if err != nil {
			keep = append(keep, n) // unknown: keep protecting
			continue
		}
		if anyNeedsData(statuses, w.downloadDir) {
			keep = append(keep, n)
			continue
		}
		w.mu.Lock()
		delete(w.arch.demoted, n)
		w.mu.Unlock()
	}
	return keep
}

func anyNeedsData(statuses []string, downloadDir string) bool {
	for _, st := range statuses {
		if archivedRetention(Download{Name: "x", Status: st}, downloadDir) {
			return true
		}
	}
	return false
}

// resumeUnarchived finds the rows this process had quiesced that are no
// longer archived without an Unarchive call here (unarchived on an edge node,
// or with their Drive publication) and resumes them like Unarchive does.
// Deleted rows are just forgotten.
func (w *Worker) resumeUnarchived(rows []Download) {
	still := make(map[int]struct{}, len(rows))
	for _, d := range rows {
		still[d.ID] = struct{}{}
	}
	var gone []int
	w.mu.Lock()
	for id := range w.arch.quiesced {
		if _, ok := still[id]; !ok {
			gone = append(gone, id)
		}
	}
	w.mu.Unlock()
	for _, id := range gone {
		d, err := w.store.lookupForDelete(w.readCtx(), id, 0, true)
		if err != nil {
			continue // retry next sweep
		}
		if d == nil || d.Archived() {
			w.mu.Lock()
			delete(w.arch.quiesced, id)
			w.mu.Unlock()
			continue
		}
		w.unarchiveLocked(*d)
	}
}
