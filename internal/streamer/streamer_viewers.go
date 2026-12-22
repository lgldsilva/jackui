package streamer

import (
	"log"
	"strings"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

// viewerGrace is how long a stream-only torrent lingers after its last viewer
// leaves before being dropped. Short enough to stop seeding promptly, long
// enough to absorb a quick reopen and React StrictMode's dev double-mount.
const viewerGrace = 8 * time.Second

// viewerLeaseDefault bounds how long a viewer lease is trusted without
// activity. AcquireViewer stamps the lease and every real byte read with
// viewers on the torrent (trackingReader.bumpAccess) renews it, so the TTL
// counts from the last moment someone was actually watching: a dead tab (the
// frontend has no pagehide/beforeunload release) stops renewing and is
// evicted after the TTL, while a paused player is evicted only after TTL +
// IdleTimeout of true silence.
const viewerLeaseDefault = 2 * time.Hour

// leaseTTL returns the effective viewer-lease TTL (Config override or default).
func (s *Streamer) leaseTTL() time.Duration {
	if s.cfg.ViewerLeaseTTL > 0 {
		return s.cfg.ViewerLeaseTTL
	}
	return viewerLeaseDefault
}

// leaseFresh reports whether a viewer lease is trusted at now for the given
// TTL: unknown age (zero leaseAt — impossible in prod) is conservatively
// fresh. The SINGLE definition of "is this lease still watching", shared by
// the idle reaper and the drop guards, so a dead client's lease expires
// everywhere at once.
func (e *entry) leaseFresh(ttl time.Duration, now time.Time) bool {
	return e.leaseAt.IsZero() || now.Sub(e.leaseAt) < ttl
}

// AcquireViewer registers an open player session ("lease") on a torrent and
// cancels any pending drop. Called when the player opens a stream. No-op if the
// torrent isn't active (e.g. a local file, which lives outside the streamer).
func (s *Streamer) AcquireViewer(hash metainfo.Hash) { s.AcquireViewerFor(hash, "") }

// AcquireViewerFor is AcquireViewer with a lease owner; only a release by the
// same owner (ReleaseViewerFor) can end this lease. Empty owner = legacy
// anonymous lease.
func (s *Streamer) AcquireViewerFor(hash metainfo.Hash, owner string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.active[hash]
	if !ok {
		return
	}
	if owner != "" {
		if e.viewerOwners == nil {
			e.viewerOwners = map[string]int{}
		}
		e.viewerOwners[owner]++
	}
	e.viewers++
	e.leaseAt = time.Now()
	e.lastAccess = time.Now()
	if owner != BackgroundViewer {
		e.limits.viewedAt = e.leaseAt
	}
	s.enforceLimitsLocked(e, e.leaseAt)
	if e.dropTimer != nil {
		e.dropTimer.Stop()
		e.dropTimer = nil
	}
}

// ReleaseViewer drops a player session's lease. When the LAST viewer leaves a
// stream-only (non-download) torrent, it schedules a drop after viewerGrace
// instead of dropping eagerly — so other viewers keep streaming and a quick
// reopen cancels the teardown.
//
// Returns (scheduled, lastViewer). scheduled is true when a drop was scheduled.
// lastViewer is true whenever THIS call removed the final viewer — even when the
// torrent is kept alive (background download or seed-tracker): the HLS transcode
// exists only to feed the player, so the caller must stop it once nobody is
// watching, while the torrent keeps seeding/downloading on its own.
func (s *Streamer) ReleaseViewer(hash metainfo.Hash) (scheduled, lastViewer bool) {
	return s.ReleaseViewerFor(hash, "")
}

// ReleaseViewerFor releases one lease held by owner. A release that matches
// no lease (owner holds none, or no viewers at all) is a no-op returning
// (false, false): it must never report lastViewer, because the caller then
// tears down every HLS transcode for the hash.
func (s *Streamer) ReleaseViewerFor(hash metainfo.Hash, owner string) (scheduled, lastViewer bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.active[hash]
	if !ok || !e.takeLease(owner) {
		return false, false
	}
	if owner != BackgroundViewer {
		// Whoever still reads without a lease says so with the next read.
		e.limits.lastStreamed = time.Time{}
	}
	s.enforceLimitsLocked(e, time.Now())
	if e.viewers > 0 {
		return false, false // another viewer still watching
	}
	// No viewers left — the caller stops the HLS transcode regardless of what
	// keeps the torrent alive below.
	// Deliberate background downloads stay alive regardless of viewers.
	if _, protected := s.downloads[e.t.Name()]; protected {
		return false, true
	}
	// Seed-tracker torrents keep uploading after the viewer leaves — never drop.
	if s.shouldKeepSeeding(e.t) {
		return false, true
	}
	if e.dropTimer != nil {
		e.dropTimer.Stop()
	}
	e.dropTimer = time.AfterFunc(viewerGrace, func() { s.dropIfStillIdle(hash, e) })
	return true, true
}

// dropIfStillIdle runs when a viewer-lease grace timer fires. It drops the
// torrent only if nothing changed in the meantime: same entry still active, no
// viewers re-acquired, and not a protected download.
func (s *Streamer) dropIfStillIdle(hash metainfo.Hash, e *entry) {
	s.mu.Lock()
	cur, ok := s.active[hash]
	if !ok || cur != e || e.viewers > 0 {
		s.mu.Unlock()
		return
	}
	if _, protected := s.downloads[e.t.Name()]; protected {
		s.mu.Unlock()
		return
	}
	if s.shouldKeepSeeding(e.t) {
		e.dropTimer = nil
		s.mu.Unlock()
		return
	}
	// Do not drop a torrent another reader is actively streaming: a co-watcher
	// without a viewer lease (leases are best-effort) still refreshes lastAccess
	// on every read via trackingReader. Same guard as drop() in streamer_io.go —
	// without it the grace fire 8s after ONE viewer closed killed a SURVIVING
	// viewer's mid-playback torrent.
	if time.Since(e.lastAccess) < activeReadGuard {
		s.mu.Unlock()
		return
	}
	delete(s.active, hash)
	s.forgetRelocatedLocked(hash)
	e.dropTimer = nil
	s.mu.Unlock()
	log.Printf("streamer: dropping stream-only torrent %s (%s) — no viewers", e.t.Name(), hash.HexString()[:8])
	e.t.Drop()
	s.purgeVerifiedFiles(hash)
}

// takeLease consumes one lease of owner; false when there is none to take.
func (e *entry) takeLease(owner string) bool {
	if e.viewers <= 0 {
		return false
	}
	if owner != "" {
		if e.viewerOwners[owner] <= 0 {
			return false
		}
		e.viewerOwners[owner]--
		if e.viewerOwners[owner] == 0 {
			delete(e.viewerOwners, owner)
		}
	}
	e.viewers--
	return true
}

// ViewedBy reports whether any fresh viewer lease on hash belongs to userKey
// (auth.UserKey, "u<id>"). Lease owners are "<userKey>:<playback>", so the
// match is on the "<userKey>:" prefix. Used to authorize a viewer to control a
// stream-only torrent it is watching.
func (s *Streamer) ViewedBy(hash metainfo.Hash, userKey string) bool {
	if s == nil || userKey == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.active[hash]
	if !ok || !e.leaseFresh(s.leaseTTL(), time.Now()) {
		return false
	}
	prefix := userKey + ":"
	for owner, n := range e.viewerOwners {
		if n > 0 && strings.HasPrefix(owner, prefix) {
			return true
		}
	}
	return false
}
