package watchlist

import (
	"context"
	"log"
	"time"

	"github.com/lgldsilva/jackui/internal/jackett"
)

// arm schedules the next check BEFORE searching: a failing Jackett must not
// leave the item "due" forever, or every scheduler tick would retry it.
// last_checked therefore records the last ATTEMPT, except for a baseline: it
// stays unset until the baseline is taken, or everything the next pass found
// would look new and be downloaded.
func (w *Worker) arm(ctx context.Context, wl *Watchlist, baseline bool) {
	mark := w.store.MarkChecked
	if baseline {
		mark = w.store.rearm
	}
	if err := mark(ctx, wl.ID, nextCheckTime(wl.Schedule, time.Now(), w.interval)); err != nil {
		log.Printf("watchlist[%d]: scheduling the next check failed: %v", wl.ID, err)
	}
}

// seedBaseline records the current results as seen, silently.
func (w *Worker) seedBaseline(ctx context.Context, wl *Watchlist, results []jackett.Result) {
	for _, r := range results {
		if r.Seeders < wl.MinSeeders || r.InfoHash == "" {
			continue
		}
		if _, err := markSeen(ctx, w.store.db, wl.ID, r); err != nil {
			log.Printf("watchlist[%d]: MarkSeen failed: %v", wl.ID, err)
		}
	}
	if err := w.store.finishBaseline(ctx, wl); err != nil {
		log.Printf("watchlist[%d]: finishing the baseline failed: %v", wl.ID, err)
	}
}

// rearm is MarkChecked for a pass that has yet to take its baseline.
func (s *Store) rearm(ctx context.Context, watchlistID int, next time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE watchlists SET next_check_at=? WHERE id=?`, next.UTC(), watchlistID)
	return err
}

// finishBaseline records that wl's current results are known. A query edited
// during the search still needs its own baseline. Whatever an older release
// left waiting belongs to a search the user has since replaced.
func (s *Store) finishBaseline(ctx context.Context, wl *Watchlist) error {
	_, err := s.db.ExecContext(ctx, `
		WITH stale AS (DELETE FROM watchlist_backlog WHERE watchlist_id=?)
		UPDATE watchlists SET last_checked=CURRENT_TIMESTAMP WHERE id=? AND query=?
	`, wl.ID, wl.ID, wl.Query)
	return err
}
