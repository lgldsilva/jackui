package watchlist

import (
	"context"
	"log"
	"time"

	"github.com/lgldsilva/jackui/internal/jackett"
)

// An indexer that joins or comes back shows an established watch hundreds of
// old releases at once. These bound what that can queue: a release that finds
// the backlog full is only announced, and one that waited too long is dropped.
const (
	maxBacklog    = 30
	maxBacklogAge = 30 * 24 * time.Hour
)

// markSeenForLater is markSeen for a release the watch wants to download. It
// is recorded and put in the backlog together, before anything is queued: a
// failure or a shutdown in between would otherwise leave it seen and never
// downloaded. The watch is locked, which makes the limit exact, and checked
// again: one edited since the pass read it has dropped its backlog and must
// not get this release.
func (s *Store) markSeenForLater(ctx context.Context, wl *Watchlist, r jackett.Result) (isNew bool, err error) {
	// Most results are old: do not take the lock for those.
	var seen bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM watchlist_seen WHERE watchlist_id=? AND info_hash=?)`,
		wl.ID, r.InfoHash).Scan(&seen); err != nil || seen {
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var current bool
	if err := tx.QueryRowContext(ctx, `SELECT auto_download<>0 AND query=? AND category=? FROM watchlists WHERE id=? FOR NO KEY UPDATE`,
		wl.Query, wl.Category, wl.ID).Scan(&current); err != nil {
		return false, err
	}
	if isNew, err = markSeen(ctx, tx, wl.ID, r); err != nil {
		return false, err
	}
	if isNew && current {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO watchlist_backlog(watchlist_id, info_hash, query, category, tracker) SELECT ?, ?, ?, ?, ?
			WHERE (SELECT COUNT(*) FROM watchlist_backlog WHERE watchlist_id=?) < ?
		`, wl.ID, r.InfoHash, wl.Query, wl.Category, storable(r.Tracker), wl.ID, maxBacklog); err != nil {
			return false, err
		}
	}
	return isNew, tx.Commit()
}

// backlog lists the releases waiting for a watchlist: the untried first, then
// those refused longest ago, so none can hold back the others. Those another
// search found are left out.
func (s *Store) backlog(ctx context.Context, watchlistID int) ([]jackett.Result, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT s.info_hash, s.title, s.magnet, s.seeders, s.size, b.tracker
		FROM watchlist_backlog b
		JOIN watchlists w ON w.id=b.watchlist_id AND w.query=b.query AND w.category=b.category
		JOIN watchlist_seen s ON s.watchlist_id=b.watchlist_id AND s.info_hash=b.info_hash
		WHERE b.watchlist_id=?
		ORDER BY b.tried_at NULLS FIRST, b.found_at, b.info_hash
	`, watchlistID)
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

// purgeBacklog drops what waited too long, and what another search left behind,
// which would take up the limit.
func (s *Store) purgeBacklog(ctx context.Context, watchlistID int) error {
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM watchlist_backlog b USING watchlists w
		WHERE b.watchlist_id=? AND w.id=b.watchlist_id
		  AND (b.found_at<? OR w.query<>b.query OR w.category<>b.category)
	`, watchlistID, time.Now().Add(-maxBacklogAge).UTC())
	return err
}

func (s *Store) dropFromBacklog(ctx context.Context, watchlistID int, infoHash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM watchlist_backlog WHERE watchlist_id=? AND info_hash=?`, watchlistID, infoHash)
	return err
}

func (s *Store) markTried(ctx context.Context, watchlistID int, infoHash string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE watchlist_backlog SET tried_at=clock_timestamp() WHERE watchlist_id=? AND info_hash=?`,
		watchlistID, infoHash)
	return err
}

// stillPending checks one release just before dispatch. An edit can empty the
// backlog and re-enable the same search while the previous enqueue runs.
func (s *Store) stillPending(ctx context.Context, wl *Watchlist, hash string) (bool, error) {
	var pending bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM watchlist_backlog b JOIN watchlists w ON w.id=b.watchlist_id
		WHERE b.watchlist_id=? AND b.info_hash=? AND w.user_id=? AND w.auto_download<>0
		  AND w.query=b.query AND w.category=b.category AND w.query=? AND w.category=?
		  AND w.min_seeders=? AND w.min_resolution=? AND w.max_size_bytes=? AND w.codec=?
	)`, wl.ID, hash, wl.UserID, wl.Query, wl.Category, wl.MinSeeders, wl.MinResolution, wl.MaxSizeBytes, wl.Codec).Scan(&pending)
	return pending, err
}

// autoPass is what one pass has done with a watch's backlog so far.
type autoPass struct {
	tried  map[string]bool
	queued map[string]bool
	failed int
}

func newAutoPass() *autoPass {
	return &autoPass{tried: map[string]bool{}, queued: map[string]bool{}}
}

// spent: the pass queued its share, or failed as often, which most likely
// means that the queue is away.
func (p *autoPass) spent() bool { return len(p.queued) >= maxAutoPerPass || p.failed >= maxAutoPerPass }

// drainBacklog queues waiting releases within the pass's cap. No notification
// of its own: these hits were announced when found.
func (w *Worker) drainBacklog(ctx context.Context, wl *Watchlist, p *autoPass) {
	if !wl.AutoDownload || w.enqueuer == nil || p.spent() {
		return
	}
	if err := w.store.purgeBacklog(ctx, wl.ID); err != nil {
		log.Printf("watchlist[%d]: purging the backlog failed: %v", wl.ID, err)
	}
	waiting, err := w.store.backlog(ctx, wl.ID)
	if err != nil {
		log.Printf("watchlist[%d]: reading the backlog failed: %v", wl.ID, err)
		return
	}
	for _, r := range waiting {
		if p.spent() || ctx.Err() != nil {
			return
		}
		if p.tried[r.InfoHash] {
			continue
		}
		pending, err := w.store.stillPending(ctx, wl, r.InfoHash)
		if err != nil {
			log.Printf("watchlist[%d]: checking a waiting release failed: %v", wl.ID, err)
			return
		}
		if !pending {
			continue
		}
		p.tried[r.InfoHash] = true
		if r.Seeders < wl.MinSeeders || !w.wantsAuto(wl, r) {
			w.settle(wl, "dropping a filtered release", w.store.dropFromBacklog(ctx, wl.ID, r.InfoHash))
			continue
		}
		w.autoDownload(ctx, wl, r, p)
	}
}

// autoDownload hands one waiting release to the downloads queue and settles it
// in the backlog. The two run on one ctx that survives a pass cancelled by
// shutdown. A crash between them is harmless: the owner has the torrent by
// then, so the next pass only takes the release out.
func (w *Worker) autoDownload(ctx context.Context, wl *Watchlist, r jackett.Result, p *autoPass) {
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	added, err := w.enqueuer.EnqueueMagnet(fctx, wl.UserID, r.InfoHash, r.Title, pickMagnet(r), r.Tracker)
	switch {
	case err != nil:
		p.failed++
		log.Printf("watchlist[%d]: auto-download enqueue failed: %v", wl.ID, err)
		w.settle(wl, "postponing a release", w.store.markTried(fctx, wl.ID, r.InfoHash))
	case !added:
		w.settle(wl, "dropping a release its owner has", w.store.dropFromBacklog(fctx, wl.ID, r.InfoHash))
	default:
		p.queued[r.InfoHash] = true
		log.Printf("watchlist[%d]: auto-download enqueued %q (user %d)", wl.ID, r.Title, wl.UserID)
		w.settle(wl, "MarkAutoDownloaded", w.store.MarkAutoDownloaded(fctx, wl.ID, r.InfoHash))
	}
}

func (w *Worker) settle(wl *Watchlist, what string, err error) {
	if err != nil {
		log.Printf("watchlist[%d]: %s failed: %v", wl.ID, what, err)
	}
}
