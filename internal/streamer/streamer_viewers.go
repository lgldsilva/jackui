package streamer

import (
	"strings"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

// viewerGrace is how long a stream-only torrent lingers after its last viewer
// leaves before the grace timer's FIRST fire. That fire refuses (and
// re-arms) while the torrent was read within stopAfter() — the read guard is
// its floor — so the actual drop happens once nothing has accessed the
// torrent for stopAfter() after the last viewer left, never earlier than
// viewerGrace. Short enough to stop seeding promptly, long enough to absorb a
// quick reopen and React StrictMode's dev double-mount.
const viewerGrace = 8 * time.Second

// viewerLeaseDefault bounds how long a viewer lease is trusted without
// activity. AcquireViewer stamps the lease and every real byte read with
// viewers on the torrent (trackingReader.bumpAccess) renews it, so the TTL
// counts from the last moment someone was actually watching: a client that
// dies without sending a release (crash, killed mobile app, a discarded
// BFCache page) stops renewing and is evicted after the TTL, while a paused
// player is evicted only after TTL + IdleTimeout of true silence.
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
	s.dropIdleTimerLocked(e)
}

// ReleaseViewer drops a player session's lease. When the LAST viewer leaves a
// stream-only torrent — neither a background download nor a seed to keep;
// favourites are NOT exempt — it arms the grace drop (which re-arms itself
// until the window has passed since the release AND since the last read)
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
	// The grace window starts at THIS release: releasedAt is the release
	// anchor the callback measures from (alongside lastAccess), so the full
	// window always runs after the last viewer leaves. Set on the only path
	// that arms the timer, immediately before the arm; while closing nothing
	// is armed and the stamp is harmless.
	e.releasedAt = time.Now()
	if !s.armDropTimerLocked(hash, e, viewerGrace) {
		return false, true // shutting down: Close() forbids arming, nothing scheduled
	}
	return true, true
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
