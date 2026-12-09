package publicationseed

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
)

// linkState is one link with the downloads row it points at (nil: gone).
type linkState struct {
	Link
	hash metainfo.Hash
	row  *downloads.Download
}

// live is what the still-wanted links hold: their rows and torrents. A row
// or torrent another live link uses is never removed or stopped.
type live struct {
	rows   map[int64]bool
	hashes map[metainfo.Hash]bool
}

func (l live) wanted(st linkState) bool {
	return st.Requested && st.row != nil && st.row.SeedStoppedAt == nil && !st.dormant()
}

// dormant: the owner archived the publication (or its seed row). The seed is
// stopped but nothing is forgotten or removed: the row, the link and the
// request stay, so unarchiving resumes it.
func (st linkState) dormant() bool {
	return st.Archived || (st.row != nil && st.row.Archived())
}

// reconcileLinks undoes the links whose request was withdrawn (stop the seed,
// remove its row), forgets the requests whose row the user removed or
// stopped, keeps the others healthy, then sweeps the kept rows no intent
// references.
func (r *Reconciler) reconcileLinks(ctx context.Context, links []Link) {
	states, lv, ok := r.loadLinks(ctx, links)
	if !ok {
		return // a row could not be read: decide nothing this tick
	}
	for _, st := range states {
		switch {
		case !st.Requested:
			if st.row != nil && !r.release(ctx, st.OwnerID, st.row, st.hash, lv) {
				continue // the row survived: keep the link and retry next tick
			}
			r.unlink(ctx, st.Link)
		case st.dormant() && st.row != nil:
			r.park(ctx, st, lv)
		case !lv.wanted(st):
			r.forget(ctx, st, lv)
		default:
			r.keepHealthy(ctx, st)
		}
	}
	r.sweepOrphans(ctx, lv)
}

func (r *Reconciler) loadLinks(ctx context.Context, links []Link) ([]linkState, live, bool) {
	lv := live{rows: map[int64]bool{}, hashes: map[metainfo.Hash]bool{}}
	states := make([]linkState, 0, len(links))
	for _, l := range links {
		st, err := r.loadLink(ctx, l)
		if err != nil {
			slog.Error("publicationseed: read the seed row", "intent", l.IntentID, "err", err)
			return nil, lv, false
		}
		if st == nil {
			continue
		}
		if lv.wanted(*st) {
			lv.rows[st.DownloadID] = true
			lv.hashes[st.hash] = true
		} else if st.Requested && st.dormant() {
			lv.rows[st.DownloadID] = true // parked: never removed, never swept
		}
		states = append(states, *st)
	}
	return states, lv, true
}

// loadLink reads a link's downloads row; nil for a link with an unreadable
// source (left alone).
func (r *Reconciler) loadLink(ctx context.Context, l Link) (*linkState, error) {
	hash, _, err := parseSource(l.SourcePath)
	if err != nil {
		return nil, nil
	}
	row, err := r.Downloads.Get(ctx, int(l.OwnerID), int(l.DownloadID))
	if errors.Is(err, sql.ErrNoRows) {
		return &linkState{Link: l, hash: hash}, nil
	}
	if err != nil {
		return nil, err
	}
	return &linkState{Link: l, hash: hash, row: row}, nil
}

// keepHealthy re-pins a wanted seed and checks it still reads its Drive
// copy: a missing copy is reported, a torrent not active on the relocated
// storage (dropped, restarted while the mount was down) is re-activated.
func (r *Reconciler) keepHealthy(ctx context.Context, st linkState) {
	r.unpark(st.hash)
	r.Seeder.PinSeed(st.hash)
	if !st.row.KeepSeeding {
		return
	}
	if err := checkFile(st.row.FilePath, st.row.FileSize, r.fs.Lstat); err != nil {
		r.setError(ctx, st.IntentID, st.SeedError, errMountUnavailable.Error())
		return
	}
	if !r.Seeder.IsRelocated(st.hash) {
		r.activate(ctx, st.IntentID, st.SeedError, st.hash, st.row)
		return
	}
	r.setError(ctx, st.IntentID, st.SeedError, "")
}

// forget drops a request whose row the user removed or stopped: that is
// the user's "stop". A row that seemed gone is re-read first: only a row
// truly gone (not a transient read) clears the request.
func (r *Reconciler) forget(ctx context.Context, st linkState, lv live) {
	reason := errSeedStopped
	if st.row == nil {
		again, err := r.loadLink(ctx, st.Link)
		if err != nil || again == nil || again.row != nil {
			return // readable again (or unreadable): decide next tick
		}
		reason = errSeedRemoved
	}
	if err := r.Intents.Forget(ctx, st.IntentID, st.DownloadID, reason.Error()); err != nil {
		slog.Error("publicationseed: forget the seed", "intent", st.IntentID, "err", err)
		return
	}
	if !lv.hashes[st.hash] {
		r.Seeder.UnpinSeed(st.hash)
	}
}

// release stops seeding a row the reconciler created (kept seed) unless a
// live link still uses it, then removes the row. A row the user owned
// before is only unpinned. False when the row could not be removed.
func (r *Reconciler) release(ctx context.Context, owner int64, row *downloads.Download, hash metainfo.Hash, lv live) bool {
	if lv.rows[int64(row.ID)] {
		return true
	}
	if !row.KeepSeeding {
		if !lv.hashes[hash] {
			r.Seeder.UnpinSeed(hash)
		}
		return true
	}
	if !lv.hashes[hash] {
		r.stopSeed(ctx, row, hash)
	}
	if _, err := r.Downloads.DeleteScoped(ctx, int(owner), row.ID, false); err != nil {
		slog.Error("publicationseed: remove the seed row", "download", row.ID, "err", err)
		return false
	}
	return true
}

// stopSeed stops a kept seed's torrent, unless another completed row (any
// owner) or a seed-tracker still needs it: then it is only unpinned, its
// persisted auto-seed (shared by info hash) left alone. DropSeed's refusal
// (a viewer) still unpins; the idle GC reclaims the torrent later.
func (r *Reconciler) stopSeed(ctx context.Context, row *downloads.Download, hash metainfo.Hash) {
	other, err := r.Downloads.OtherCompletedRow(ctx, row.InfoHash, row.ID)
	if err != nil || other || r.Seeder.MatchesSeedTrackerCached(hash) {
		r.Seeder.UnpinSeed(hash)
		return
	}
	_ = r.Seeder.DropSeed(hash)
}

// sweepOrphans removes the kept rows no intent links (a crash or a DB error
// between creating and linking one, a link cleared by hand).
func (r *Reconciler) sweepOrphans(ctx context.Context, lv live) {
	orphans, err := r.Intents.OrphanSeeds(ctx)
	if err != nil {
		slog.Error("publicationseed: list orphan seeds", "err", err)
		return
	}
	for i := range orphans {
		row := &orphans[i]
		var h metainfo.Hash
		if err := h.FromHexString(row.InfoHash); err != nil {
			continue
		}
		slog.Info("publicationseed: removing an orphan Drive seed", "download", row.ID)
		r.release(ctx, int64(row.UserID), row, h, lv)
	}
}

func (r *Reconciler) unlink(ctx context.Context, l Link) {
	if err := r.Intents.Unlink(ctx, l.IntentID, l.DownloadID); err != nil {
		slog.Error("publicationseed: unlink the seed", "intent", l.IntentID, "err", err)
	}
}

// park stops the seed of an archived link once per process (the boot seeding
// already skips the archived row): unpinned, and dropped unless another live
// link or row still seeds the torrent. The row, the link and the request are
// kept — archive never removes anything.
func (r *Reconciler) park(ctx context.Context, st linkState, lv live) {
	if lv.hashes[st.hash] {
		return // another live link seeds this torrent
	}
	r.mu.Lock()
	done := r.parked[st.hash]
	r.parked[st.hash] = true
	r.mu.Unlock()
	if !done {
		r.stopSeed(ctx, st.row, st.hash)
	}
}

// unpark forgets a parked torrent once its link is live again.
func (r *Reconciler) unpark(hash metainfo.Hash) {
	r.mu.Lock()
	delete(r.parked, hash)
	r.mu.Unlock()
}
