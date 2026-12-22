package watchlist

import (
	"context"
	"log"

	"github.com/lgldsilva/jackui/internal/jackett"
)

// backlogBatch bounds how much of a backlog one pass reads. Releases that no
// longer pass the filters leave it as they are read, so none blocks the rest.
const backlogBatch = 200

// recordSeen marks r as seen and, when later is set, keeps it for a next pass.
func (s *Store) recordSeen(ctx context.Context, wl *Watchlist, r jackett.Result, later bool) (isNew bool, err error) {
	if later {
		return s.markSeenForLater(ctx, wl, r)
	}
	return markSeen(ctx, s.db, wl.ID, r)
}

// markSeenForLater is markSeen for a release the pass has no budget left for:
// it is recorded and put in the backlog together, or a shutdown in between
// would leave it seen and never downloaded. The watch is locked and checked
// again because the pass may hold a stale copy: a watch edited meanwhile has
// dropped its backlog and must not get this one.
func (s *Store) markSeenForLater(ctx context.Context, wl *Watchlist, r jackett.Result) (isNew bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var current bool
	if err := tx.QueryRowContext(ctx, `SELECT auto_download<>0 AND query=? FROM watchlists WHERE id=? FOR SHARE`,
		wl.Query, wl.ID).Scan(&current); err != nil {
		return false, err
	}
	if isNew, err = markSeen(ctx, tx, wl.ID, r); err != nil {
		return false, err
	}
	if isNew && current {
		if _, err := tx.ExecContext(ctx, `INSERT INTO watchlist_backlog(watchlist_id, info_hash, query, tracker) VALUES(?, ?, ?, ?)`,
			wl.ID, r.InfoHash, wl.Query, r.Tracker); err != nil {
			return false, err
		}
	}
	return isNew, tx.Commit()
}

// backlog lists the releases waiting for a watchlist, oldest first. Those a
// previous query found are left out.
func (s *Store) backlog(ctx context.Context, watchlistID int) ([]jackett.Result, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT s.info_hash, s.title, s.magnet, s.seeders, s.size, b.tracker
		FROM watchlist_backlog b
		JOIN watchlists w ON w.id=b.watchlist_id AND w.query=b.query
		JOIN watchlist_seen s ON s.watchlist_id=b.watchlist_id AND s.info_hash=b.info_hash
		WHERE b.watchlist_id=?
		ORDER BY b.found_at, b.info_hash LIMIT ?
	`, watchlistID, backlogBatch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []jackett.Result
	for rows.Next() {
		var r jackett.Result
		if err := rows.Scan(&r.InfoHash, &r.Title, &r.MagnetURI, &r.Seeders, &r.Size, &r.Tracker); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) dropFromBacklog(ctx context.Context, watchlistID int, infoHash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM watchlist_backlog WHERE watchlist_id=? AND info_hash=?`, watchlistID, infoHash)
	return err
}

// drainBacklog queues what earlier passes had no budget for and returns how
// many it queued: they count against this pass's cap. It stops at the first
// failure, which would meet every other release too, and leaves the rest
// waiting. No notification: these hits were announced when found.
func (w *Worker) drainBacklog(ctx context.Context, wl *Watchlist) int {
	if !wl.AutoDownload || w.enqueuer == nil {
		return 0
	}
	waiting, err := w.store.backlog(ctx, wl.ID)
	if err != nil {
		log.Printf("watchlist[%d]: reading the backlog failed: %v", wl.ID, err)
		return 0
	}
	queued := 0
	for _, r := range waiting {
		if queued == maxAutoPerPass || ctx.Err() != nil {
			break
		}
		if r.Seeders < wl.MinSeeders || !w.wantsAuto(wl, r) {
			if err := w.store.dropFromBacklog(ctx, wl.ID, r.InfoHash); err != nil {
				log.Printf("watchlist[%d]: dropping a filtered release failed: %v", wl.ID, err)
			}
			continue
		}
		if !w.autoDownload(ctx, wl, r) {
			break
		}
		queued++
	}
	return queued
}
