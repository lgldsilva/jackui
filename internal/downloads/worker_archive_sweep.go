package downloads

import (
	"log"

	"github.com/anacrolix/torrent/metainfo"
)

// archiveSweepTicks is the archive sweep cadence in ticks (default 2s
// interval → every 30s). The first tick sweeps too.
const archiveSweepTicks = 15

// maybeSweepArchived runs sweepArchived every archiveSweepTicks ticks.
func (w *Worker) maybeSweepArchived() {
	w.mu.Lock()
	due := w.archiveTicks%archiveSweepTicks == 0
	w.archiveTicks++
	w.mu.Unlock()
	if due {
		w.sweepArchived()
	}
}

// sweepArchived re-derives the archived rows' runtime state from the DB (see
// the model in worker_archive.go): the retained data set, and a quiesce of
// every archived row not yet quiesced or whose torrent is loaded again. A
// quiesced row whose torrent stays unloaded costs nothing but the list read.
func (w *Worker) sweepArchived() {
	if w.store == nil || w.streamer == nil {
		return
	}
	w.archiveMu.Lock()
	defer w.archiveMu.Unlock()
	rows, err := w.store.ListArchived(w.readCtx())
	if err != nil {
		log.Printf("downloads: archive sweep list failed: %v", err)
		return
	}
	names := make([]string, 0, len(rows))
	live := make(map[int]struct{}, len(rows))
	for _, d := range rows {
		live[d.ID] = struct{}{}
		if archivedRetention(d, w.downloadDir) {
			names = append(names, d.Name)
		}
		if d.Status != StatusMoving && w.needsQuiesce(d) {
			w.archiveLocked(d)
		}
	}
	w.streamer.SetRetainedFiles(names)
	w.mu.Lock()
	for id := range w.quiesced {
		if _, ok := live[id]; !ok {
			delete(w.quiesced, id)
		}
	}
	w.mu.Unlock()
}

// needsQuiesce reports whether an archived row must be quiesced (again): never
// quiesced in this process, or its torrent is loaded.
func (w *Worker) needsQuiesce(d Download) bool {
	w.mu.Lock()
	_, done := w.quiesced[d.ID]
	w.mu.Unlock()
	if !done {
		return true
	}
	h := parseHash(d.InfoHash)
	return h != (metainfo.Hash{}) && w.hashLoaded != nil && w.hashLoaded(h)
}

// bootArchived prepares an archived row at boot: its data is retained (never
// registered — that would keep its torrent alive) and an interrupted move is
// flipped back to `downloading` like any other, so unarchiving re-runs it.
func bootArchived(cfg WorkerConfig, d Download) {
	if d.Status == StatusMoving {
		rescueInterruptedMove(cfg, d)
		return
	}
	if archivedRetention(d, cfg.DownloadDir) {
		cfg.Streamer.RetainFiles(d.Name)
	}
}

// protectForMove keeps a re-dispatched move's cache source from the GC: a
// registration for a live row, a retention for an archived one (whose torrent
// must not be kept alive).
func protectForMove(cfg WorkerConfig, d Download) {
	if d.Archived() {
		cfg.Streamer.RetainFiles(d.Name)
		return
	}
	cfg.Streamer.RegisterDownload(d.Name)
}
