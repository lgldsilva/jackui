package downloads

import (
	"fmt"
	"log"

	"github.com/lgldsilva/jackui/internal/transfer"
)

// checkGroupCompletion fires the post-download move ONCE for a per-file selected
// torrent when EVERY wanted file is on disk. On a partial group (some files still
// downloading, or a wanted row not yet active) it's a no-op — the move waits
// until the torrent is fully done, so there's one move, one ntfy, one AI-rename
// decision per torrent. Whole-torrent groups never reach here (reconcileGroup
// routes them through the single-row whole path).
func (w *Worker) checkGroupCompletion(g Group, state groupState) {
	if !w.groupCompletionEligible(g, state) {
		return
	}
	w.completeGroup(g, state)
}

// groupCompletionEligible reports whether the torrent is fully done and safe to
// finalize. TWO conditions must hold:
//
//  1. Every member the tick GROUPED (the active/downloading rows) is tracked and
//     has all its bytes on disk (groupAllComplete).
//  2. The torrent has NO other WANTED row still pending in the store — a sibling
//     file the user selected that's `queued` (not yet promoted) or `downloading`
//     but absent from THIS group's snapshot. Without this, the tick — which only
//     sees `downloading` rows (ListActive) — would finalize the torrent while a
//     queued sibling's file is still missing (the premature-completion bug).
func (w *Worker) groupCompletionEligible(g Group, state groupState) bool {
	if !w.groupAllComplete(g, state) {
		return false
	}
	hash := g.Members[0].InfoHash
	if hash == "" {
		return true // hashless pre-metadata row: no siblings to wait on
	}
	siblings, err := w.store.WantedRowsByHash(w.readCtx(), g.Members[0].UserID, hash)
	if err != nil {
		log.Printf("downloads: completion sibling check for %s failed: %v", g.Key, err)
		return false // be conservative — don't finalize on a read error
	}
	inGroup := make(map[int]bool, len(g.Members))
	for _, m := range g.Members {
		inGroup[m.ID] = true
	}
	for _, s := range siblings {
		if s.IsWholeTorrent() {
			continue // a whole row is its own group; not part of this per-file set
		}
		if !inGroup[s.ID] {
			return false // a wanted sibling outside this group's snapshot → wait
		}
	}
	return true
}

// groupAllComplete reports whether every selected member of the group is tracked
// AND has all its bytes on disk, verified. A not-yet-tracked or still-downloading member
// keeps the group incomplete.
func (w *Worker) groupAllComplete(g Group, state groupState) bool {
	for _, m := range g.Members {
		td := state.tracked[m.ID]
		if td == nil {
			return false
		}
		completed, total, ok := td.progress()
		if !ok || total <= 0 || completed < total {
			return false
		}
	}
	// Apart from the loop above: it walks the pieces, so only once all is there.
	for _, m := range g.Members {
		if !state.tracked[m.ID].verified() {
			return false
		}
	}
	return true
}

// groupMover is one transitioned member's move plan: the download row plus its
// torrent-relative path and byte length (captured before untracking).
type groupMover struct {
	row     Download
	relPath string
	length  int64
	move    *completionMove // nil when the move was not dispatched by completeGroup
}

// completeGroup runs the post-download move ONCE for a multi-file selected
// torrent. It flips the DOWNLOADING rows to `moving` with a STATUS-GUARDED batch
// (a row paused/removed between the tick snapshot and now is skipped, not
// clobbered), captures the move plan for ONLY the rows that transitioned,
// untracks them (keeping eviction protection alive for the copy), and submits ONE
// transfer job. Multi-file groups skip AI-rename (the chain targets one media
// file, like whole-torrent). A single-file group falls through to the per-row
// checkCompletion so its single-file move + AI-rename path is unchanged.
func (w *Worker) completeGroup(g Group, state groupState) {
	if len(g.Members) == 1 {
		w.checkCompletion(g.Members[0], state.tracked[g.Members[0].ID])
		return
	}
	name := state.tracked[g.Members[0].ID].name
	mv := w.beginMove(name, g.Members[0].InfoHash, g.memberIDs()...)
	moved, err := w.store.MoveGroup(w.writeCtx(), g.memberIDs())
	if err != nil {
		log.Printf("downloads: set group %s moving: %v", g.Key, err)
	}
	if err != nil || len(moved) == 0 {
		w.endMove(mv)
		return // the next tick retries, or nothing transitioned (all paused/removed)
	}
	movers, total := planGroupMove(g, state, moved, mv)
	w.releaseMoveRows(mv, rowsNotMoving(g, movers)...)
	if len(movers) == 0 {
		return // nothing resolvable to relocate: the stuck-moving sweep re-dispatches
	}
	w.mu.Lock()
	for _, id := range moved {
		delete(w.tracked, id)
	}
	w.mu.Unlock()
	// Group members share one owner; use the first member's userID for the dock.
	job := w.tracker.SubmitFor(g.Members[0].UserID, name, "download-move", len(movers), total, func(job *transfer.Job) {
		defer w.endMove(mv)
		w.runGroupCompletionMove(g, name, movers, total, job)
	})
	w.bindMoveJob(mv, job)
}

// planGroupMove captures the relocation of the members that did flip to
// `moving` and have a resolved file.
func planGroupMove(g Group, state groupState, moved []int, mv *completionMove) (movers []groupMover, total int64) {
	movedSet := make(map[int]bool, len(moved))
	for _, id := range moved {
		movedSet[id] = true
	}
	movers = make([]groupMover, 0, len(moved))
	for _, m := range g.Members {
		mt := state.tracked[m.ID]
		if !movedSet[m.ID] || mt == nil || mt.file == nil {
			continue
		}
		movers = append(movers, groupMover{row: m, relPath: mt.file.Path(), length: mt.file.Length(), move: mv})
		total += mt.file.Length()
	}
	return movers, total
}

func rowsNotMoving(g Group, movers []groupMover) []int {
	moving := make(map[int]bool, len(movers))
	for _, mv := range movers {
		moving[mv.row.ID] = true
	}
	var ids []int
	for _, m := range g.Members {
		if !moving[m.ID] {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

// moveGroupFiles relocates each selected file from the cache into its per-torrent
// destination, preserving the torrent's internal tree, and records EACH member's
// own destination path (item 6 fix: a member never ends up pointing at the bare
// torrent directory). Idempotent per file (moveTreeEntry skips a file already at
// the destination — covers download-to-bulk, where the data was written straight
// to the dest and the "move" is a no-op). A canceled job or a missing file aborts
// with an error so runGroupCompletionMove marks the group failed.
func (w *Worker) moveGroupFiles(g Group, name string, movers []groupMover, job *transfer.Job) error {
	// The whole batch lands under the representative's folder, so it and every
	// row being recorded there are checked before the first file moves.
	rows := make([]Download, 0, len(movers)+1)
	rows = append(rows, g.Members[0])
	for _, mv := range movers {
		rows = append(rows, mv.row)
	}
	if !w.rowsAllowed(w.readCtx(), rows, name) {
		return errDestinationDenied
	}
	destDir := w.completionDest(g.Members[0], name)
	if destDir == "" {
		return nil // legacy mode (no destination configured): keep files in DataDir
	}
	for _, mv := range movers {
		if job.Canceled() {
			return fmt.Errorf("transfer canceled")
		}
		if w.leftMove(mv.move, mv.row.ID) {
			continue // row deleted: its file stays in the cache, no longer protected
		}
		if err := w.moveGroupFile(destDir, name, mv, job); err != nil {
			return err
		}
	}
	return nil
}

// moveGroupFile relocates one member's file and records its final path.
func (w *Worker) moveGroupFile(destDir, name string, mv groupMover, job *transfer.Job) error {
	moved, err := moveTreeEntry(job.Context(), w.dataDir, destDir, name, mv.relPath, job.AddBytesFunc())
	if err != nil || !moved { // not moved: BEP 47 pad entry — nothing to record
		return err
	}
	dst, err := wholeTorrentDest(destDir, name, mv.relPath)
	if err != nil {
		return err
	}
	if e := w.store.SetFilePath(w.writeCtx(), mv.row.UserID, mv.row.ID, dst); e != nil {
		log.Printf("downloads: set file_path #%d: %v", mv.row.ID, e)
	}
	job.FileDone()
	return nil
}
