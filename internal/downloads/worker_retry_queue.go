package downloads

import (
	"context"
	"log"
	"time"
)

// RequeueWaiting sends the given rows back to the end of their queue tier, in
// one statement so a torrent's rows never show half demoted. Only rows still
// `downloading` change: a concurrent pause or removal wins. Returns the new
// queued_since of each.
func (s *Store) RequeueWaiting(ctx context.Context, ids []int) (map[int]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `UPDATE downloads SET status=?, queued_since=CURRENT_TIMESTAMP
		WHERE id IN (SELECT id FROM downloads WHERE id = ANY(?) AND status=? ORDER BY id FOR UPDATE)
		RETURNING id, queued_since`, StatusQueued, int64s(ids), StatusDownloading)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int]time.Time, len(ids))
	for rows.Next() {
		var id int
		var since time.Time
		if err := rows.Scan(&id, &since); err != nil {
			return nil, err
		}
		out[id] = since
	}
	return out, rows.Err()
}

// requeueToWait frees the slot of rows whose wait was just set. It reports
// whether they wait: false when all were paused or removed meanwhile. After a
// failed write they stay `downloading` and wait in their slot.
func (w *Worker) requeueToWait(rows []Download) bool {
	if len(rows) == 0 {
		return false
	}
	ids := append(downloadIDs(rows), w.holdRiders(rows[0])...)
	since, err := w.store.RequeueWaiting(w.writeCtx(), ids)
	if err != nil {
		log.Printf("downloads: requeue #%d to wait: %v", rows[0].ID, err)
		return true
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, id := range ids {
		at, ok := since[id]
		if !ok {
			w.retries.forget(id)
		} else if iw := w.retries.rows[id]; iw != nil {
			iw.queuedSince = at
		}
	}
	return len(since) > 0
}

// holdRiders gives the per-file rows that ride along with a whole-torrent row
// (see Group.isWhole) the same wait. They have no init of their own, and left
// `downloading` they would keep the slot and start one.
func (w *Worker) holdRiders(d Download) []int {
	if !d.IsWholeTorrent() {
		return nil
	}
	rows, err := w.store.WantedRowsByHash(w.writeCtx(), d.UserID, d.InfoHash)
	if err != nil {
		log.Printf("downloads: rows of torrent %s: %v", d.InfoHash, err)
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	var ids []int
	for _, r := range rows {
		if r.ID != d.ID && r.Status == StatusDownloading {
			w.retries.fail(r, true)
			ids = append(ids, r.ID)
		}
	}
	return ids
}

// dueRows leaves out of the scheduler's input the torrents waiting for their
// next try: they take no slot and preempt nobody. It also forgets the retry
// state of rows that left the queue (paused, archived, removed).
func (w *Worker) dueRows(rows []Download) []Download {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.retries.rows) == 0 {
		return rows
	}
	present := make(map[int]bool, len(rows))
	for _, d := range rows {
		present[d.ID] = true
	}
	for id := range w.retries.rows {
		if !present[id] {
			w.retries.forget(id)
		}
	}
	due := make([]Download, 0, len(rows))
	for _, g := range GroupRows(rows) {
		if !w.groupWaitsLocked(g) {
			due = append(due, g.Members...)
		}
	}
	return due
}

// groupWaitsLocked reports whether every row of the torrent waits. One that does
// not (a file just added, a row the user resumed) takes the others along, as
// they share the init. Caller holds w.mu.
func (w *Worker) groupWaitsLocked(g Group) bool {
	waits := true
	for _, d := range g.Members {
		iw := w.retries.rows[d.ID]
		if iw != nil && d.Status == StatusQueued && iw.touchedBy(d) {
			w.retries.forget(d.ID)
		}
		waits = waits && d.Status == StatusQueued && w.retries.waiting(d.ID)
	}
	if waits {
		return true
	}
	for _, d := range g.Members {
		if iw := w.retries.rows[d.ID]; iw != nil && d.Status == StatusQueued {
			iw.until = time.Time{}
		}
	}
	return false
}
