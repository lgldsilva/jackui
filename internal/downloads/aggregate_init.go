package downloads

import (
	"context"
	"log"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

// startGroupInit launches ONE init goroutine for an entire torrent group: it
// resolves the magnet + waits for metadata ONCE, then marks every SELECTED file
// wanted (file priorities) and cancels the rest, tracking each member. A single
// member (single-file or whole-torrent) reuses the existing per-row init so those
// paths — and their tests — are byte-for-byte unchanged.
func (w *Worker) startGroupInit(g Group) {
	g.Members = w.startable(g.Members)
	if len(g.Members) == 0 {
		return
	}
	if len(g.Members) == 1 {
		w.startInit(g.Members[0]) // single-file or whole-torrent: unchanged path
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	ctx = withInitGen(ctx, w.registerGroupPending(g, cancel))
	w.doneWG.Add(1)
	go w.initGroup(ctx, g)
}

// registerGroupPending records the shared init-cancel under EVERY member's id, so
// the tick cleanup / Remove / preempt path can abort the group init by cancelling
// any one member (cancel is idempotent). clearGroupPending removes the entries
// when the init goroutine exits.
func (w *Worker) registerGroupPending(g Group, cancel context.CancelFunc) uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	// One generation for the whole group: every member's entry is stamped with it.
	var gen uint64
	for i, m := range g.Members {
		if i == 0 {
			gen = w.setPendingLocked(m.ID, m.InfoHash, cancel)
			continue
		}
		w.setPendingLocked(m.ID, m.InfoHash, cancel)
		w.pendingGen[m.ID] = gen
	}
	return gen
}

// initGroup resolves a multi-file selected group's torrent ONCE, applies file
// priorities (selected → Download, the rest → Cancel) with a single dedup'd
// piece verify, and tracks every selected member. Runs in its own goroutine so a
// slow swarm never blocks the tick. On EnsureActive/metadata failure the whole
// group is retried/failed via the representative row.
func (w *Worker) initGroup(ctx context.Context, g Group) {
	defer w.doneWG.Done()
	defer w.clearGroupPending(ctx, g)

	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	if !w.groupDestinationAllowed(ctx, g) {
		w.failOrRetryGroup(ctx, g, errDestinationDenied.Error())
		return
	}
	rep := g.Members[0]
	hash, err := w.ensureActiveWithFallback(ctx, &rep)
	if err != nil {
		log.Printf("downloads: group #%d (%q) load torrent: %q", rep.ID, rep.InfoHash, err.Error())
		w.failOrRetryGroup(ctx, g, loadTorrentFailure(err))
		return
	}
	defer w.releaseDeletedInit(hash, g.Members...)
	w.attributePending(ctx, hash, g.Members...)
	t, ok := w.streamer.Client().Torrent(hash)
	if !ok {
		w.failOrRetryGroup(ctx, g, "torrent gone after EnsureActive")
		return
	}
	select {
	case <-t.GotInfo():
	case <-ctx.Done():
		w.failOrRetryGroup(ctx, g, "timeout waiting for metadata")
		return
	}
	if !w.rowsAllowed(ctx, g.Members, t.Name()) {
		w.failOrRetryGroup(ctx, g, errDestinationDenied.Error())
		return
	}
	w.applyFilePriorities(ctx, g, hash, t)
}

// applyFilePriorities marks the group's SELECTED files wanted (Download) and the
// files no row wants unwanted (Cancel), verifying only the selected files' pieces once each
// (the streamer dedups per (hash,file)), then persists metadata + tracks each
// selected member. ONE EnsureActive (already done) + selected-only verifies —
// never an N-file whole-torrent re-hash.
func (w *Worker) applyFilePriorities(ctx context.Context, g Group, hash metainfo.Hash, t *torrent.Torrent) {
	files := t.Files()
	name := t.Name()
	if !w.admitFiles(ctx, hash, g.Members, files) {
		return
	}
	for _, m := range g.Members {
		// A member removed while this shared init was resolving metadata must NOT be
		// marked wanted / tracked — that would resurrect a deleted row and fetch a
		// file the user just cancelled. The tombstone is the authoritative guard.
		// Same for a member whose init was cancelled after GotInfo (preempt/pause
		// re-queued it): marking it wanted would download a queued row until the
		// next tick undid it.
		if w.isRemoved(m.ID) || !w.stillInitOwner(ctx, m.ID) {
			continue
		}
		idx, ok := w.resolveFileIndex(&m, files)
		if !ok {
			continue
		}
		if err := w.streamer.VerifyFile(ctx, hash, idx); err != nil {
			log.Printf("downloads: verify selected file #%d: %v", m.ID, err)
		}
		w.claimAndWant(ctx, m.ID, hash, files[idx])
		w.persistMemberMetadata(m, t, files[idx], name)
		w.trackMember(ctx, m, t, files[idx], name, hash)
	}
	// Everything no row wants stays unwanted (PiecePriorityNone) so anacrolix never
	// fetches it — the whole point of per-file selection on a multi-file torrent.
	// "No row" spans every user: the handle is shared, so a file another user's
	// row is downloading must survive this group's init.
	w.reconcileFilePriorities(hash, files)
}

// persistMemberMetadata writes a member row's resolved name/path/size and freezes
// its completion destination (mirrors initDownload's persistence for one row).
func (w *Worker) persistMemberMetadata(d Download, t *torrent.Torrent, f *torrent.File, name string) {
	filePath, fileSize := w.initFilePath(d, t, f, name)
	if err := w.store.UpdateMetadata(w.writeCtx(), d.UserID, d.ID, name, filePath, fileSize); err != nil {
		log.Printf("downloads: update metadata #%d: %v", d.ID, err)
	}
	if dest := w.completionDest(d, name); dest != "" {
		if err := w.store.SetCompletionDest(w.writeCtx(), d.UserID, d.ID, dest); err != nil {
			log.Printf("downloads: set completion_dest #%d: %v", d.ID, err)
		}
	}
}

// clearGroupPending removes every member's pending entry and deletion tombstone
// once the group init goroutine exits (mirrors initDownload's deferred cleanup,
// per-id so a reused id starts clean).
func (w *Worker) clearGroupPending(ctx context.Context, g Group) {
	gen := initGen(ctx)
	w.mu.Lock()
	for _, m := range g.Members {
		w.releasePendingLocked(m.ID, gen)
	}
	w.mu.Unlock()
}

// failOrRetryGroup applies the init-failure handling to every member so a
// transient group-init failure retries on the next tick (or fails the whole
// group at the cap). The metric is recorded ONCE for the torrent (aggregate
// model: a multi-file torrent is one queue unit), not once per member row.
func (w *Worker) failOrRetryGroup(ctx context.Context, g Group, msg string) {
	outcome := initOutcomeNone
	for _, m := range g.Members {
		outcome = max(outcome, w.applyInitFailure(ctx, m, msg))
	}
	recordInitOutcome(ctx, outcome)
}

// isRemoved reports whether a download ID carries a deletion tombstone (Remove()
// landed while a shared init was in flight). Takes w.mu briefly.
func (w *Worker) isRemoved(id int) bool {
	w.mu.Lock()
	_, tomb := w.removed[id]
	w.mu.Unlock()
	return tomb
}

// trackMember registers eviction protection and adds a member's trackedDL under
// w.mu, honoring the deletion tombstone so a row removed mid-tick isn't
// resurrected, and the init's ownership: a row paused meanwhile (its first chunk
// hit a full disk) must not make its file wanted again.
func (w *Worker) trackMember(ctx context.Context, d Download, t *torrent.Torrent, f *torrent.File, name string, hash metainfo.Hash) {
	w.streamer.RegisterDownload(name)
	now := time.Now()
	td := &trackedDL{
		id: d.ID, userID: d.UserID, infoHash: d.InfoHash, hash: hash,
		torrent: t, file: f, name: name,
		startedAt: now, lastProgressAt: now,
	}
	td.lastProgressBytes, _, _ = td.progress()
	w.mu.Lock()
	if _, tomb := w.removed[d.ID]; tomb || !w.ownsPendingLocked(d.ID, initGen(ctx)) {
		w.mu.Unlock()
		w.unregisterByName(name)
		return
	}
	w.tracked[d.ID] = td
	delete(w.retries, d.ID)
	w.mu.Unlock()
	if b, _, _ := td.progress(); b > 0 {
		if err := w.store.UpdateProgress(w.writeCtx(), d.UserID, d.ID, b); err != nil {
			log.Printf("downloads: initial progress #%d: %v", d.ID, err)
		}
	}
}

// unregisterByName drops eviction protection for a torrent name unless a tracked
// sibling still needs it (mirrors unregisterLocked but by name, for the abort
// path where there's no trackedDL to pass).
func (w *Worker) unregisterByName(name string) {
	w.releaseProtection(name, metainfo.Hash{}, -1)
}
