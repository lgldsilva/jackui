package streamer

import (
	"log"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

// stopAfter is how long nothing may access a stream-only torrent after its
// last viewer left before the grace timer may drop it. A read inside the
// window counts as watched (trackingReader bumps lastAccess on every read).
// The read guard is the floor: the first grace fire (viewerGrace, 8s) always
// lands inside it, so a shorter window could never be observed. The knob is
// stream.stop_after_seconds / JACKUI_STOP_AFTER_SECONDS.
func (s *Streamer) stopAfter() time.Duration {
	return max(s.cfg.StopAfter, activeReadGuard)
}

// armDropTimerLocked (re)arms the post-viewer grace drop for entry e. The
// generation counter is what lets a callback detect that it was superseded —
// the alternative (the closure referencing its own timer variable) does not
// compile. Caller holds s.mu.
func (s *Streamer) armDropTimerLocked(hash metainfo.Hash, e *entry, d time.Duration) {
	e.dropGen++
	gen := e.dropGen
	e.dropTimer = time.AfterFunc(d, func() { s.dropIfStillIdle(hash, e, gen) })
}

// dropIdleTimerLocked cancels any pending grace timer AND invalidates a
// callback that already fired and is waiting on s.mu — Timer.Stop does not
// wait for a running callback, so the generation bump is the only defense.
// Caller holds s.mu.
func (s *Streamer) dropIdleTimerLocked(e *entry) {
	e.dropGen++
	if e.dropTimer != nil {
		e.dropTimer.Stop()
		e.dropTimer = nil
	}
}

// invalidateGraceTimersLocked cancels the grace timer of every active entry.
// Used on shutdown, after which no grace callback may re-arm or drop. Caller
// holds s.mu.
func (s *Streamer) invalidateGraceTimersLocked() {
	for _, e := range s.active {
		s.dropIdleTimerLocked(e)
	}
}

// dropIfStillIdle is the grace-timer callback: it drops a stream-only torrent
// once nothing has accessed it for stopAfter() after the last viewer left.
// The decision runs under s.mu; the log, t.Drop() and the dedup purge run
// outside it (Drop takes the anacrolix client lock and stalls storage).
func (s *Streamer) dropIfStillIdle(hash metainfo.Hash, e *entry, gen uint64) {
	victim := s.graceDropVictim(hash, e, gen)
	if victim == nil {
		return
	}
	log.Printf("streamer: dropping stream-only torrent %s (%s) — no viewers", victim.Name(), hash.HexString()[:8])
	victim.Drop()
	s.purgeVerifiedFiles(hash)
}

// graceDropVictim evaluates the grace callback's checks under s.mu and returns
// the torrent to drop (nil = keep). A refusal that can still make progress (a
// recent read) re-arms the timer for the remaining window — a one-shot
// viewerGrace timer always fired inside stopAfter(), so nothing dropped the
// torrent until the idle reaper. A terminal refusal (background download,
// seed-tracker/pinned) clears the timer instead: the torrent is kept for its
// own reasons and re-arming forever would be pure churn.
func (s *Streamer) graceDropVictim(hash metainfo.Hash, e *entry, gen uint64) *torrent.Torrent {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active[hash] != e {
		return nil // entry replaced or already gone
	}
	if e.dropGen != gen {
		return nil // obsolete: superseded by a re-arm, a re-acquire or an invalidation
	}
	if e.viewers > 0 {
		return nil // defensive: Acquire already installed its own timer state
	}
	if _, protected := s.downloads[e.t.Name()]; protected {
		e.dropTimer = nil
		return nil
	}
	if s.shouldKeepSeeding(e.t) {
		e.dropTimer = nil
		return nil
	}
	// A co-watcher without a viewer lease (leases are best-effort) still
	// refreshes lastAccess on every read via trackingReader. Same guard as
	// drop() in streamer_io.go — without it the grace fire killed a SURVIVING
	// viewer's mid-playback torrent.
	if since := time.Since(e.lastAccess); since < s.stopAfter() {
		s.armDropTimerLocked(hash, e, max(s.stopAfter()-since, time.Second))
		return nil
	}
	// Invalidate the grace timer through the helper, like every other removal
	// from s.active: Stop on the already-fired timer is a harmless no-op, the
	// generation bump is what obsoletes any other stale callback holding e.
	s.dropIdleTimerLocked(e)
	delete(s.active, hash)
	s.forgetRelocatedLocked(hash)
	return e.t
}
