package publicationseed

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
)

// linkState is one link with the downloads row it points at (nil: gone).
type linkState struct {
	Link
	hash metainfo.Hash
	row  *downloads.Download
	// revoked: the owner lost the destination grant or the drive permission.
	revoked bool
	blocked bool
	// brokenPack: a seeding link of a multi-file pack that is no longer
	// whole (markBrokenPacks); it is undone, never kept seeding.
	brokenPack bool
	// packDormant: a link of a whole pack one of whose files is archived;
	// parked with it (markBrokenPacks).
	packDormant bool
	// stoppingRows: the torrent's rows no link keeps seeding this tick
	// (markStoppingRows); stopping the torrent ignores them.
	stoppingRows []int64
}

// live is what the still-wanted links hold: their rows and torrents. A row
// or torrent another live link uses is never removed or stopped.
type live struct {
	rows   map[int64]bool
	hashes map[metainfo.Hash]bool
	// stopped: torrents released rows already stopped this tick (a broken
	// pack releases one row per file; one stop is enough).
	stopped map[metainfo.Hash]bool
}

func (l live) wanted(st linkState) bool {
	return seeding(st) && !st.brokenPack
}

// dormant: the owner archived the publication (or its seed row), or may no
// longer publish it. The seed is stopped but nothing is forgotten or removed:
// the row, the link and the request stay, so unarchiving or granting again
// resumes it.
func (st linkState) dormant() bool {
	return st.Archived || st.blocked || st.revoked || st.packDormant || (st.row != nil && st.row.Archived())
}

// reconcileLinks undoes the links whose request was withdrawn (stop the seed,
// remove its row), parks those of owners who may no longer publish, forgets the requests whose row the user removed or
// stopped, keeps the others healthy, then sweeps the kept rows no intent
// references.
func (r *Reconciler) reconcileLinks(ctx context.Context, links []Link, owners map[int64]error) {
	states, lv, ok := r.loadLinks(ctx, links, owners)
	if !ok {
		return // a row could not be read: decide nothing this tick
	}
	wanted := twinsWanted(states, lv)
	released := map[int64]bool{}
	refused := map[packKey]bool{}
	for _, st := range states {
		switch {
		case !st.Requested:
			if st.row != nil && !r.release(ctx, st, lv) {
				continue // the row survived: keep the link and retry next tick
			}
			r.unlink(ctx, st.Link)
		case st.dormant() && st.row != nil:
			if st.blocked {
				r.setError(ctx, st.IntentID, st.SeedError, trackerBlocked)
			} else if st.revoked {
				r.setError(ctx, st.IntentID, st.SeedError, errNotAllowed.Error())
			}
			r.park(ctx, st, lv)
		case st.brokenPack:
			r.breakPack(ctx, st, lv, released)
		case !lv.wanted(st):
			r.forget(ctx, st, lv)
		default:
			if !r.keepHealthy(ctx, st, refused) {
				// All replacements of this hash share the same seed layout.
				delete(wanted, st.hash)
			}
		}
	}
	r.Seeder.SyncTwins(wanted)
	r.sweepOrphans(ctx, lv)
}

// twinsWanted lists, by torrent, the owners with a live Drive seed of it.
func twinsWanted(states []linkState, lv live) map[metainfo.Hash][]int64 {
	out := map[metainfo.Hash][]int64{}
	for _, st := range states {
		if lv.wanted(st) && st.row.KeepSeeding && !slices.Contains(out[st.hash], st.OwnerID) {
			out[st.hash] = append(out[st.hash], st.OwnerID)
		}
	}
	return out
}

func (r *Reconciler) loadLinks(ctx context.Context, links []Link, owners map[int64]error) ([]linkState, live, bool) {
	lv := live{rows: map[int64]bool{}, hashes: map[metainfo.Hash]bool{}, stopped: map[metainfo.Hash]bool{}}
	allowed := map[metainfo.Hash]bool{}
	states := make([]linkState, 0, len(links))
	for _, l := range links {
		st, err := r.loadLink(ctx, l)
		if err != nil {
			slog.Error("publicationseed: read the seed row", "intent", l.IntentID, "err", err)
			return nil, lv, false
		}
		if st != nil {
			st.revoked = r.revoked(ctx, l, owners)
			if _, ok := allowed[st.hash]; !ok {
				allowed[st.hash] = r.Seeder.MatchesSeedTrackerCached(st.hash)
			}
			st.blocked = !allowed[st.hash]
			states = append(states, *st)
		}
	}
	r.markBrokenPacks(ctx, states)
	for _, st := range states {
		if lv.wanted(st) {
			lv.rows[st.DownloadID] = true
			lv.hashes[st.hash] = true
		} else if st.Requested && st.dormant() {
			lv.rows[st.DownloadID] = true // parked: never removed, never swept
		}
	}
	markStoppingRows(states, lv)
	return states, lv, true
}

// revoked: a wanted link whose owner may no longer publish it. A policy that
// does not answer changes nothing: a running seed goes on and a stopped one
// stays stopped until it does.
func (r *Reconciler) revoked(ctx context.Context, l Link, owners map[int64]error) bool {
	if !l.Requested {
		return false
	}
	err := errNotAllowed
	if !l.NoGrant {
		err = r.ownerAllowed(ctx, l.OwnerID, owners)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case errors.Is(err, errNotAllowed):
		if r.refused == nil {
			r.refused = map[string]bool{}
		}
		r.refused[l.IntentID] = true
	case err == nil:
		delete(r.refused, l.IntentID)
	}
	return r.refused[l.IntentID]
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
// storage (dropped, restarted while the mount was down) is re-activated. A
// torrent its tracker refuses keeps running and is reported on one link of the
// pack (told holds the packs already reported this tick): one reason is enough
// to stop it counting as seeded, and a pack may have thousands of files.
func (r *Reconciler) keepHealthy(ctx context.Context, st linkState, told map[packKey]bool) (available bool) {
	r.unpark(st.hash)
	r.Seeder.PinSeed(st.hash)
	if !st.row.KeepSeeding {
		return true
	}
	if err := checkFile(st.row.FilePath, st.row.FileSize, r.fs.Lstat); err != nil {
		r.setError(ctx, st.IntentID, st.SeedError, errMountUnavailable.Error())
		return false
	}
	if !r.Seeder.IsRelocated(st.hash) {
		r.reactivate(ctx, st)
		return true
	}
	reason := ""
	if key := keyOf(st); !told[key] && r.Seeder.TrackerRefused(st.hash, st.OwnerID) {
		told[key] = true
		reason = errTrackerRefused.Error()
	}
	r.setError(ctx, st.IntentID, st.SeedError, reason)
	return true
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
func (r *Reconciler) release(ctx context.Context, st linkState, lv live) bool {
	row, hash := st.row, st.hash
	if lv.rows[int64(row.ID)] {
		return true
	}
	if !row.KeepSeeding {
		if !lv.hashes[hash] {
			r.Seeder.UnpinSeed(hash)
		}
		return true
	}
	if !lv.hashes[hash] && !lv.stopped[hash] {
		lv.stopped[hash] = true
		r.stopSeed(ctx, st)
	}
	if _, err := r.Downloads.DeleteScoped(ctx, int(st.OwnerID), row.ID, false); err != nil {
		slog.Error("publicationseed: remove the seed row", "download", row.ID, "err", err)
		return false
	}
	return true
}

// stopSeed stops a kept seed's torrent, unless another completed row (any
// owner) still needs it: then it is only unpinned, its
// persisted auto-seed (shared by info hash) left alone. DropSeed's refusal
// (a viewer) still unpins; the idle GC reclaims the torrent later.
func (r *Reconciler) stopSeed(ctx context.Context, st linkState) {
	if r.stillNeeded(ctx, st) {
		r.Seeder.UnpinSeed(st.hash)
		return
	}
	_ = r.Seeder.DropSeed(st.hash)
}

// stillNeeded: somebody else wants the torrent running (or that could not be
// told).
func (r *Reconciler) stillNeeded(ctx context.Context, st linkState) bool {
	other, err := r.Downloads.OtherCompletedRowExcept(ctx, st.row.InfoHash, append([]int64{int64(st.row.ID)}, st.stoppingRows...))
	return err != nil || other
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
		r.release(ctx, linkState{Link: Link{OwnerID: int64(row.UserID)}, hash: h, row: row}, lv)
	}
}

func (r *Reconciler) unlink(ctx context.Context, l Link) bool {
	if err := r.Intents.Unlink(ctx, l.IntentID, l.DownloadID); err != nil {
		slog.Error("publicationseed: unlink the seed", "intent", l.IntentID, "err", err)
		return false
	}
	return true
}

// park stops the seed of an archived or revoked link once per process:
// unpinned, and dropped unless another live link or row still seeds the
// torrent. The boot seeding skips the archived row only, so a parked PACK (its
// siblings are not archived) may seed until the first tick after a restart
// parks it again. A revoked seed found pinned again (a restart, a resume) is
// stopped again; a torrent somebody is only playing is left alone. The row, the link and the request are kept — parking never
// removes anything.
func (r *Reconciler) park(ctx context.Context, st linkState, lv live) {
	if lv.hashes[st.hash] {
		return // another live link seeds this torrent
	}
	r.mu.Lock()
	done := r.parked[st.hash]
	r.parked[st.hash] = true
	r.mu.Unlock()
	if !done {
		lv.stopped[st.hash] = true
		r.stopSeed(ctx, st)
		return
	}
	if st.revoked && !lv.stopped[st.hash] && r.Seeder.IsSeedPinned(st.hash) && !r.stillNeeded(ctx, st) {
		lv.stopped[st.hash] = true
		_ = r.Seeder.DropSeed(st.hash)
	}
}

// unpark forgets a parked torrent once its link is live again.
func (r *Reconciler) unpark(hash metainfo.Hash) {
	r.mu.Lock()
	delete(r.parked, hash)
	r.mu.Unlock()
}
