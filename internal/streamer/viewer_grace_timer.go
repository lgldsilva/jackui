package streamer

import (
	"log"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

// stopAfter is how long a stream-only torrent may linger before the grace
// timer drops it: dropped once this many seconds have passed since its last
// viewer left AND since its last read; a read restarts the count
// (trackingReader bumps lastAccess on every read). A stream-only torrent is
// one that is neither a background download nor a seed to keep (pinned, or a
// configured seed-tracker) — favourites are NOT exempt: they protect the
// cached data from eviction, they do not keep the torrent active. The read
// guard is the floor: the first grace fire (viewerGrace, 8s) always lands
// inside it, so a shorter window could never be observed. The knob is
// stream.stop_after_seconds / JACKUI_STOP_AFTER_SECONDS.
func (s *Streamer) stopAfter() time.Duration {
	return max(s.cfg.StopAfter, activeReadGuard)
}

// armDropTimerLocked (re)arms the post-viewer grace drop for entry e. The
// generation counter is what lets a callback detect that it was superseded:
// a closure holding its own timer variable cannot — once the callback has
// already fired, Timer.Stop does not wait for it, so the timer it captured
// cannot tell it "you were replaced", while the generation, checked under
// s.mu, can. Reports whether a timer was armed: false while s.closing (Close()
// invalidated the grace timers; nothing may arm one past it, and the caller
// must not report a drop as scheduled). Caller holds s.mu.
func (s *Streamer) armDropTimerLocked(hash metainfo.Hash, e *entry, d time.Duration) bool {
	if s.closing {
		return false
	}
	e.dropGen++
	gen := e.dropGen
	e.dropTimer = time.AfterFunc(d, func() { s.dropIfStillIdle(hash, e, gen) })
	return true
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
// Used on shutdown. Together with s.closing this is the invariant: after
// Close() no grace callback may run or drop, and a late ReleaseViewerFor
// cannot re-arm — armDropTimerLocked refuses while closing. Caller holds s.mu.
func (s *Streamer) invalidateGraceTimersLocked() {
	for _, e := range s.active {
		s.dropIdleTimerLocked(e)
	}
}

// dropIfStillIdle is the grace-timer callback: it drops a stream-only torrent
// once nothing has accessed it for stopAfter() after the last viewer left.
// The decision runs under s.mu; the log, t.Drop(), the LRU mtime stamp and the
// dedup purge run outside it (Drop takes the anacrolix client lock and stalls
// storage).
func (s *Streamer) dropIfStillIdle(hash metainfo.Hash, e *entry, gen uint64) {
	victim, stamp := s.graceDropVictim(hash, e, gen)
	if victim == nil {
		return
	}
	log.Printf("streamer: dropping stream-only torrent %q (%s) — no viewers", victim.Name(), hash.HexString()[:8])
	s.closeTwin(hash)
	victim.Drop()
	// Mirror the idle reaper's exit order: watched torrents leave through this
	// timer, so without the stamp their directories keep an old mtime and the
	// cache could evict a recently watched torrent before an older one.
	s.applyAccessStamps([]accessStamp{stamp})
	s.purgeVerifiedFiles(hash)
}

// graceDropVictim evaluates the grace callback's checks under s.mu and returns
// the torrent to drop (nil = keep) together with the LRU access stamp for the
// exit path (zero value whenever the torrent is kept). A refusal that can
// still make progress (a recent read or a release inside the window) re-arms
// the timer for the remaining time — a one-shot viewerGrace timer always
// fired inside stopAfter(), so nothing dropped the torrent until the idle
// reaper. A terminal refusal (background download, seed-tracker/pinned)
// clears the timer instead: the torrent is kept for its own reasons and
// re-arming forever would be pure churn.
func (s *Streamer) graceDropVictim(hash metainfo.Hash, e *entry, gen uint64) (*torrent.Torrent, accessStamp) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keep accessStamp // zero value: only the drop path returns a real stamp
	if s.active[hash] != e {
		return nil, keep // entry replaced or already gone
	}
	if s.closing {
		return nil, keep // shutdown: Close() invalidated every grace timer
	}
	if e.dropGen != gen {
		return nil, keep // obsolete: superseded by a re-arm, a re-acquire or an invalidation
	}
	if e.viewers > 0 {
		// Defensive: viewers raised WITHOUT AcquireViewerFor (embedders/tests
		// only — the handlers always go through Acquire) skip the timer cancel,
		// and this callback's own timer has FIRED. The field must not keep
		// pointing at a fired timer: dropTimer != nil means "really pending",
		// and the idle reaper skips entries with a pending timer — a stale
		// reference here would keep it off the entry forever. (The other early
		// returns stay hands-off: a newer timer may own the field there.)
		e.dropTimer = nil
		return nil, keep
	}
	if _, protected := s.downloads[e.t.Name()]; protected {
		e.dropTimer = nil
		return nil, keep
	}
	if s.shouldKeepSeeding(e.t) {
		e.dropTimer = nil
		return nil, keep
	}
	// The window runs from TWO anchors and BOTH must age out: the last read
	// (lastAccess — trackingReader bumps it) and the moment the last viewer
	// left (releasedAt, stamped by the same release that armed this timer —
	// the timer is armed only there, so the field is always set on this
	// path). Without the release anchor a torrent PAUSED longer than the
	// window was dropped viewerGrace after the player closed, instead of
	// getting the full configured window. A zero releasedAt (tests/embedders
	// that arm without a release) falls back to the read anchor alone. The
	// read anchor itself stays the guard for a co-watcher without a viewer
	// lease (leases are best-effort): it still refreshes lastAccess on every
	// read, and without it the grace fire killed a SURVIVING viewer's
	// mid-playback torrent (same guard as drop() in streamer_io.go).
	idle := time.Since(e.lastAccess)
	sinceRelease := idle
	if !e.releasedAt.IsZero() {
		sinceRelease = time.Since(e.releasedAt)
	}
	if waited := min(idle, sinceRelease); waited < s.stopAfter() {
		s.armDropTimerLocked(hash, e, max(s.stopAfter()-waited, time.Second))
		return nil, keep
	}
	// Invalidate the grace timer through the helper, like every other removal
	// from s.active: Stop on the already-fired timer is a harmless no-op, the
	// generation bump is what obsoletes any other stale callback holding e.
	// The LRU stamp is read HERE, under s.mu, before the entry is gone.
	stamp := s.lastUseLocked(e, e.lastAccess)
	s.dropIdleTimerLocked(e)
	delete(s.active, hash)
	s.forgetRelocatedLocked(hash)
	return e.t, stamp
}
