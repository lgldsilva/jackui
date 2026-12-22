package watchlist

import (
	"context"
	"log"
	"time"

	"github.com/lgldsilva/jackui/internal/jackett"
)

// sameReach holds while a watch still finds what it found when the pass read
// it. An edit that lets it find more has cleared last_checked to ask for a new
// baseline, and a pass on the old copy must not answer for that. Its arguments
// are Watchlist.reach.
const sameReach = `id=? AND query=? AND category=? AND min_seeders>=?`

func (w *Watchlist) reach() []any { return []any{w.ID, w.Query, w.Category, w.MinSeeders} }

// arm schedules the next check BEFORE searching: a failing Jackett must not
// leave the item "due" forever, or every scheduler tick would retry it.
// last_checked therefore records the last ATTEMPT, except for a baseline: it
// stays unset until the baseline is taken, or everything the next pass found
// would look new and be downloaded. It reports whether the pass may go on.
func (w *Worker) arm(ctx context.Context, wl *Watchlist) bool {
	ok, err := w.store.checkIn(ctx, wl, nextCheckTime(wl.Schedule, time.Now(), w.interval))
	if err != nil {
		log.Printf("watchlist[%d]: scheduling the next check failed: %v", wl.ID, err)
	}
	return ok
}

func (s *Store) checkIn(ctx context.Context, wl *Watchlist, next time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE watchlists SET next_check_at=?, last_checked=CASE WHEN ? THEN last_checked ELSE CURRENT_TIMESTAMP END
		WHERE `+sameReach, append([]any{next.UTC(), wl.LastChecked.IsZero()}, wl.reach()...)...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// seedBaseline records the current results as seen, silently. An empty answer
// is a baseline too. One that could not be recorded whole is not: what is
// missing would look new, so the next pass takes it again.
func (w *Worker) seedBaseline(ctx context.Context, wl *Watchlist, results []jackett.Result) {
	whole := true
	for _, r := range results {
		if r.Seeders < wl.MinSeeders || r.InfoHash == "" {
			continue
		}
		if _, err := markSeen(ctx, w.store.db, wl.ID, r); err != nil {
			log.Printf("watchlist[%d]: MarkSeen failed: %v", wl.ID, err)
			whole = false
		}
	}
	if !whole {
		return
	}
	if err := w.store.finishBaseline(ctx, wl); err != nil {
		log.Printf("watchlist[%d]: finishing the baseline failed: %v", wl.ID, err)
	}
}

func (s *Store) finishBaseline(ctx context.Context, wl *Watchlist) error {
	_, err := s.db.ExecContext(ctx, `UPDATE watchlists SET last_checked=CURRENT_TIMESTAMP WHERE `+sameReach, wl.reach()...)
	return err
}
