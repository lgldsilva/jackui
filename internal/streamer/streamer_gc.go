package streamer

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"golang.org/x/time/rate"
)

// ─── internal helpers ────────────────────────────────────────────────────────

func (s *Streamer) buildInfo(e *entry, withFiles bool) *TorrentInfo {
	t := e.t
	// The rate sample is shared state on the entry — must hold s.mu so concurrent
	// GlobalStats / Get callers see a consistent snapshot.
	s.mu.Lock()
	dn, up := sampleRateLocked(e, time.Now())
	s.mu.Unlock()
	st := t.Stats()
	info := &TorrentInfo{
		InfoHash:        t.InfoHash().HexString(),
		Name:            t.Name(),
		TotalSize:       t.Length(),
		Peers:           st.TotalPeers,
		ActivePeers:     st.ActivePeers,
		Seeders:         st.ConnectedSeeders,
		DownRate:        dn,
		UpRate:          up,
		BytesDownloaded: t.BytesCompleted(),
		BytesUploaded:   st.BytesWrittenData.Int64(),
	}

	if t.Length() > 0 {
		info.Progress = float64(t.BytesCompleted()) / float64(t.Length())
	}

	// Populate announce trackers list
	mi := t.Metainfo()
	for _, tier := range mi.UpvertedAnnounceList() {
		info.Trackers = append(info.Trackers, tier...)
	}

	if withFiles {
		s.fileListBuilds.Add(1)
		files := t.Files()
		info.Files = make([]FileInfo, 0, len(files))
		whole := s.seedGateOf(t).hiddenWhole()
		for i, f := range files {
			ext := strings.ToLower(filepath.Ext(f.Path()))
			isVideo := videoExtensions[ext]
			fi := FileInfo{
				Index:      i,
				Path:       f.Path(),
				Size:       f.Length(),
				IsVideo:    isVideo,
				Downloaded: f.BytesCompleted(),
				Priority:   labelFromPriority(f.Priority()),
			}
			if whole[i] {
				fi.Downloaded = f.Length()
			}
			if f.Length() > 0 {
				fi.Progress = float64(fi.Downloaded) / float64(f.Length())
			}
			info.Files = append(info.Files, fi)
		}
		info.PrimaryFile = pickPrimaryFile(info.Files)
	}
	return info
}

// gcLoop runs every minute and drops torrents idle longer than IdleTimeout.
func (s *Streamer) gcLoop() {
	tick := time.NewTicker(1 * time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-s.stop:
			return
		case now := <-tick.C:
			s.gcTick(now)
		}
	}
}

func (s *Streamer) gcTick(now time.Time) {
	dropped := s.dropIdleTorrents(now)
	s.purgeLoopback()
	// Purge hash-check dedup keys outside s.mu (purgeVerifiedFiles takes
	// verifiedMu — avoid nesting the two locks).
	for _, h := range dropped {
		s.purgeVerifiedFiles(h)
	}
	s.restoreLimits(now)
	s.retryLimits()
	s.stampReads()
	s.expiryTick(now)
	// Then enforce cache size cap (LRU over inactive entries)
	s.enforceCacheLimit()
	// After the eviction, which may have made room for a stream that
	// stopped on a full disk.
	s.retryFaultedWrites(now)
	// Retention watchdog: log a client-vs-active gap that outlives any
	// legitimate metadata wait (see watchOrphans).
	s.watchOrphans()
	// Persist seed-tracker torrents that got data; forget persisted
	// seeds with none on this node.
	s.tickSeeds()
	s.refusals.forgetExcept(func(h metainfo.Hash) bool {
		_, running := s.client.Torrent(h)
		return running
	})
	s.hideUnselected(now)
}

// dropIdleTorrents drops torrents idle longer than IdleTimeout (skipping active
// downloads and seed-tracker torrents) and returns the dropped hashes so the
// caller can purge their dedup keys outside s.mu.
// accessStamp records a dropped torrent's on-disk name and the last-access
// time to persist into its mtime (so LRU eviction reflects usage, not the last
// piece write).
type accessStamp struct {
	name string
	at   time.Time
}

// applyAccessStamps persists each stamp's last-access time into the on-disk
// entry's mtime (outside s.mu — Chtimes is a metadata syscall). Best-effort:
// the entry may already be gone, which is fine. Extracted from dropIdleTorrents
// so the stamping behavior is unit-testable without an anacrolix torrent
// (whose Drop() can asynchronously delete unverified data and race the test).
func (s *Streamer) applyAccessStamps(stamps []accessStamp) {
	for _, st := range stamps {
		p := filepath.Join(s.cfg.DataDir, st.name)
		_ = os.Chtimes(p, st.at, st.at) // best-effort: entry dir may be gone
		// An unfinished single-file torrent is "<name>.part" on disk.
		_ = os.Chtimes(p+partSuffix, st.at, st.at)
	}
}

func (s *Streamer) dropIdleTorrents(now time.Time) []metainfo.Hash {
	var dropped []metainfo.Hash
	var stamps []accessStamp
	var victims []*torrent.Torrent
	s.mu.Lock()
	for h, e := range s.active {
		// A pending grace timer owns this entry: stop_after is the window the
		// user configured, and the timer re-checks every protection before it
		// drops — the reaper must not pre-empt it at IdleTimeout.
		if e.dropTimer != nil {
			continue
		}
		if now.Sub(e.lastAccess) <= s.cfg.IdleTimeout {
			continue
		}
		// A player holding a viewer lease (paused, buffering, or simply idle in
		// the UI) is still "watching" — Drop() refuses viewers for the same
		// reason. Dropping here tore playback out from under a paused player,
		// and the stale viewer-close later killed a NEW entry on fresh playback.
		// The lease is only trusted for leaseTTL() past its last RENEWAL —
		// AcquireViewer or a real read with viewers (bumpAccess). The frontend
		// releases the lease when the player closes; a client that dies without
		// sending the release (crash, killed mobile app, discarded page) leaves
		// viewers > 0, so the TTL stays as the fallback. By the time the lease
		// expires the entry has also been read-idle past IdleTimeout, so nothing
		// is mid-playback. A zero leaseAt (viewers set without AcquireViewer —
		// impossible in prod, possible in tests/embedders) is unknown age and
		// stays protected.
		if e.viewers > 0 && e.leaseFresh(s.leaseTTL(), now) {
			continue
		}
		// Active downloads stay alive even when idle — the user is waiting for
		// the file to finish in background.
		if _, protected := s.downloads[e.t.Name()]; protected {
			continue
		}
		// Seed-tracker torrents keep seeding regardless of idleness.
		if s.shouldKeepSeeding(e.t) {
			continue
		}
		log.Printf("streamer: dropping idle torrent %q (%s)", e.t.Name(), h.HexString()[:8])
		stamps = append(stamps, s.lastUseLocked(e, e.lastAccess))
		s.dropIdleTimerLocked(e)
		delete(s.active, h)
		s.forgetRelocatedLocked(h)
		victims = append(victims, e.t)
		dropped = append(dropped, h)
	}
	s.mu.Unlock()
	// Drop takes the anacrolix client lock and waits for the storage to close
	// (mmap unmap / file close); under s.mu that stalled every streaming Read,
	// which takes s.mu in bumpAccess.
	for _, h := range dropped {
		s.closeTwin(h)
	}
	for _, t := range victims {
		t.Drop()
	}
	s.applyAccessStamps(stamps)
	return dropped
}

// watchOrphans is the retention watchdog for the orphan-torrent fix: every
// handle in the anacrolix client must be registered in s.active. A gap that
// survives two consecutive ticks is longer than any legitimate metadata wait
// (MetadataWait) and means handles are leaking again — log it loudly instead
// of silently re-growing memory. The gap (client.Torrents() vs active) is also
// the production metric to watch for a regression of that mechanism.
func (s *Streamer) watchOrphans() {
	if s.client == nil {
		return
	}
	// client.Torrents() takes the client's own lock — never call it under s.mu.
	nClient := len(s.client.Torrents()) - s.twinCount()
	s.mu.Lock()
	active := len(s.active)
	if nClient > active {
		s.orphanStrikes++
	} else {
		s.orphanStrikes = 0
	}
	strikes := s.orphanStrikes
	s.mu.Unlock()
	if strikes >= 2 {
		log.Printf("streamer: %d torrent handle(s) in client vs %d active — orphaned handles detected (retention watchdog)", nClient, active)
	}
}

// ─── Active torrent controls (Transmission-style) ───────────────────────────

// NewForTesting returns a Streamer with only the fields the
// non-torrent-client-touching handlers exercise (active map, downloads
// protection set, rate limiters). Opening a real anacrolix client requires
// binding UDP :42069, which collides between parallel test packages and a
// running dev server. Use this in handler/unit tests that don't need the
// torrent transport.
func NewForTesting() *Streamer {
	lifetimeCtx, lifetimeCancel := context.WithCancel(context.Background())
	return &Streamer{
		active:         make(map[metainfo.Hash]*entry),
		downloads:      make(map[string]struct{}),
		dlLimiter:      rate.NewLimiter(rate.Inf, 1<<16),
		upLimiter:      rate.NewLimiter(rate.Inf, 1<<16),
		verifiedFiles:  make(map[string]bool),
		verifyLim:      newVerifyLimiter(1),
		lifetimeCtx:    lifetimeCtx,
		lifetimeCancel: lifetimeCancel,
	}
}

// SetVerifyConcurrency sets how many piece-hash jobs may run in parallel
// (disk-bound). Independent of downloads max_active. n < 1 clamps to 1.
// Live — no restart. Safe to call with a nil Streamer.
func (s *Streamer) SetVerifyConcurrency(n int) {
	if s == nil || s.verifyLim == nil {
		return
	}
	s.verifyLim.SetLimit(n)
}

// VerifyConcurrency returns the current piece-hash concurrency cap (0 if unset).
func (s *Streamer) VerifyConcurrency() int {
	if s == nil || s.verifyLim == nil {
		return 0
	}
	return s.verifyLim.Limit()
}
