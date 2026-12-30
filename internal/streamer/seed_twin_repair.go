package streamer

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

const repairBatch = 4

// The file backend can invalidate the entire tail of a short file in Bolt
// while only updating one piece in the engine. Remember its siblings too.
type seedRepair struct {
	failedFile atomic.Int64 // last failed validation, one-based
	mu         sync.Mutex
	pending    map[int]pieceRetry
}

type pieceRetry struct {
	next  time.Time
	delay time.Duration
}

func (r *seedRepair) record(i int, missing bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !missing {
		delete(r.pending, i)
		return
	}
	if r.pending == nil {
		r.pending = map[int]pieceRetry{}
	}
	if _, ok := r.pending[i]; !ok {
		r.pending[i] = pieceRetry{}
	}
}

func (r *seedRepair) claim(now time.Time, selected []bool) []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	var due []int
	for i, retry := range r.pending {
		if !selected[i] || now.Before(retry.next) {
			continue
		}
		retry.delay = min(time.Hour, max(2*time.Minute, 2*retry.delay))
		retry.next = now.Add(retry.delay)
		r.pending[i] = retry
		due = append(due, i)
		if len(due) == repairBatch {
			break
		}
	}
	return due
}

// A failed check is never proof of completion. Only the engine's hash and
// MarkComplete can restore a verdict. N will see it on a subsequent tick.
func (s *Streamer) recoverSeed(ctx context.Context, h metainfo.Hash) {
	t, layout := s.relocatedSeed(h)
	if t == nil || s.seedPaused(h) || s.dlPieceCompletion == nil {
		return
	}
	info := t.Info()
	if info == nil || info.HasV2() {
		return
	}
	if !coversFiles(info, layout) {
		s.restoreLayout(ctx, t, info)
		return
	}
	g := s.seedGateOf(t)
	if g == nil {
		return
	}
	active, _ := s.activeFiles(h)
	selected := g.piecesOf(active, t.NumPieces())
	g.rememberIncomplete(t, selected)
	due := g.repair.claim(time.Now(), selected)
	if len(due) == 0 || !s.acquireVerify(ctx, h.HexString()) {
		return
	}
	defer s.releaseVerify(h.HexString())
	s.recheckMissing(ctx, t, g, due)
}

func (s *Streamer) recheckMissing(ctx context.Context, t *torrent.Torrent, g *seedGate, due []int) {
	h := t.InfoHash()
	for _, i := range due {
		if ctx.Err() != nil || s.activeHandle(h) != t || s.seedPaused(h) {
			return
		}
		state := t.PieceState(i)
		if !g.offers(i) || state.Hashing || state.QueuedForHash || state.Marking {
			continue
		}
		// dataMissing can give the engine a negative without writing Bolt.
		// Conversely, a short file can invalidate siblings in Bolt only.
		if !s.needsRepair(t, i, state) {
			g.repair.record(i, false)
			continue
		}
		if t.Piece(i).VerifyDataContext(ctx) != nil {
			return
		}
	}
}

func (s *Streamer) needsRepair(t *torrent.Torrent, i int, state torrent.PieceState) bool {
	if state.Ok && !state.Complete {
		return true
	}
	c, err := s.dlPieceCompletion.Get(metainfo.PieceKey{InfoHash: t.InfoHash(), Index: i})
	return err == nil && c.Ok && !c.Complete
}

func hashingSeed(t *torrent.Torrent) bool {
	return slices.ContainsFunc(t.PieceStateRuns(), func(run torrent.PieceStateRun) bool {
		return run.Hashing || run.QueuedForHash || run.Marking
	})
}

// Pick up negative verdicts loaded at boot, but never hidden or unknown data.
func (g *seedGate) rememberIncomplete(t *torrent.Torrent, selected []bool) {
	off := 0
	for _, run := range t.PieceStateRuns() {
		if run.Ok && !run.Complete && run.Err == nil && !run.Hashing && !run.QueuedForHash && !run.Marking {
			for i := off; i < off+run.Length; i++ {
				if selected[i] && g.offers(i) {
					g.repair.record(i, true)
				}
			}
		}
		off += run.Length
	}
}

// Caller holds Streamer.mu.
func (g *seedGate) inUse() bool {
	if g == nil || g.opening != 0 {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.open) > 0
}

// Resolve and validate the entire replacement before retiring an idle S.
// A cache fallback is not a repaired layout. Empty files need no Drive row.
func (s *Streamer) restoreLayout(ctx context.Context, seed *torrent.Torrent, info *metainfo.Info) {
	h := seed.InfoHash()
	s.mu.Lock()
	busy := s.seedGates[h].inUse() || s.active[h] == nil || time.Since(s.active[h].lastAccess) < activeReadGuard
	s.mu.Unlock()
	if busy || hashingSeed(seed) {
		return
	}
	cached := s.loadCachedMetainfo(h)
	if cached == nil || cached.HashInfoBytes() != h || s.fileLayoutResolver == nil {
		return
	}
	files := info.UpvertedFiles()
	layout := s.fileLayoutResolver(h, infoRelPaths(info, files))
	if !coversFiles(info, layout) || !s.checkPack(ctx, seed, files, layout) {
		return
	}
	spec := torrent.TorrentSpecFromMetaInfo(cached)
	spec.Trackers = s.seedTiers(spec.Trackers)
	if len(spec.Trackers) == 0 {
		return
	}
	spec.Storage = s.packStorage(info, h, layout)
	s.reopenSeed(ctx, seed, spec, layout)
}

func (s *Streamer) reopenSeed(ctx context.Context, seed *torrent.Torrent, spec *torrent.TorrentSpec, layout map[int]string) {
	h := seed.InfoHash()
	s.restoreMu.Lock()
	defer s.restoreMu.Unlock()
	if ctx.Err() != nil || hashingSeed(seed) || s.dropIf(h, false, seed) != nil {
		return
	}
	s.twinMu.Lock()
	s.yieldTwinLocked(specHashes(spec))
	t, fresh, err := s.openSpec(spec, func() error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return s.keepAllowed(spec)
	})
	s.twinMu.Unlock()
	if err != nil {
		return
	}
	if !fresh {
		s.endAddWait(h)
		return
	}
	s.markRelocated(h, t, layout)
	s.setSeedGate(h, gateOf(spec.Storage))
	s.registerTorrent(t)
	s.endAddWait(h)
}

func (r *seedRepair) incomplete() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.pending) > 0
}
