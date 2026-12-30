package streamer

import (
	"context"
	"log"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"golang.org/x/time/rate"
)

// TorrentLimits returns the rate limits of one torrent in bytes per second, 0
// being none. They apply on top of the global ones.
type TorrentLimits func(ctx context.Context, infoHash string) (down, up int64, err error)

// BackgroundViewer owns the lease of a publication reading a torrent: it keeps
// the torrent alive like a player's, but nobody waits for the picture.
const BackgroundViewer = "publication"

// entryLimits are the limits of one handle.
type entryLimits struct {
	read         uint64    // the read they come from (Streamer.limitsRead)
	failed       uint64    // the last read that failed: past read, one is owed
	down, up     int64     // as stored
	downNow      int64     // in force: 0 while somebody watches
	lastStreamed time.Time // last read by a player or a transcode
	viewedAt     time.Time // as entry.leaseAt, which a publication renews too
	downTo, upTo *rate.Limiter
	on           *torrent.Torrent // the handle they were set on
}

// SetTorrentLimits wires where the limits are stored and applies them to the
// torrents already running: the seeds resumed at boot start before the stores.
func (s *Streamer) SetTorrentLimits(source TorrentLimits) {
	s.mu.Lock()
	s.torrentLimits = source
	s.mu.Unlock()
	s.ApplyAllTorrentLimits()
}

// ApplyAllTorrentLimits is ApplyTorrentLimits for every running torrent.
func (s *Streamer) ApplyAllTorrentLimits() {
	if s == nil {
		return
	}
	s.mu.Lock()
	hashes := make([]metainfo.Hash, 0, len(s.active))
	for h := range s.active {
		hashes = append(hashes, h)
	}
	s.mu.Unlock()
	for _, h := range hashes {
		s.ApplyTorrentLimits(h)
	}
}

// ApplyTorrentLimits reads the stored limits of a running torrent and applies
// them. When they cannot be read the torrent keeps the ones it has until the gc
// tick tries again.
func (s *Streamer) ApplyTorrentLimits(hash metainfo.Hash) { _ = s.readLimits(hash) }

func (s *Streamer) readLimits(hash metainfo.Hash) error {
	s.mu.Lock()
	source := s.torrentLimits
	s.limitsRead++
	read := s.limitsRead
	_, running := s.active[hash]
	s.mu.Unlock()
	if source == nil || !running {
		return nil
	}
	ctx, cancel := dbCtx()
	defer cancel()
	down, up, err := source(ctx, hash.HexString())
	if err != nil {
		log.Printf("streamer: rate limits of torrent %s not applied: %v", hash.HexString(), err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.active[hash]
	if !ok {
		return err
	}
	if err != nil {
		e.limits.failed = max(e.limits.failed, read)
		return err
	}
	// A read that started later knows at least as much and may end earlier.
	if e.limits.read > read {
		return nil
	}
	e.limits.read, e.limits.down, e.limits.up = read, down, up
	s.enforceLimitsLocked(e, time.Now())
	return nil
}

// retryLimits reads again the limits whose newest read failed, up to the first
// failure: each one may take the whole database timeout.
func (s *Streamer) retryLimits() {
	s.mu.Lock()
	var owed []metainfo.Hash
	for h, e := range s.active {
		if e.limits.failed > e.limits.read {
			owed = append(owed, h)
		}
	}
	s.mu.Unlock()
	for _, h := range owed {
		if s.readLimits(h) != nil {
			return
		}
	}
}

// enforceLimitsLocked puts the stored limits in force. The download one waits
// while somebody watches: no owner of the torrent may starve a player, theirs
// or another's.
//
// Lifting a very low limit may take some seconds to be felt: a connection
// sleeps off what it last read at the old rate before it reads again.
func (s *Streamer) enforceLimitsLocked(e *entry, now time.Time) {
	l := &e.limits
	l.downNow = l.down
	if l.down > 0 && s.watchedLocked(e, now) {
		l.downNow = 0
	}
	down, up := torrentLimiter(l.downTo, l.downNow), torrentLimiter(l.upTo, l.up)
	if down != l.downTo || up != l.upTo || e.t != l.on {
		e.t.SetRateLimiters(down, up)
		if e.twin != nil {
			e.twin.SetRateLimiters(down, up)
		}
		l.downTo, l.upTo, l.on = down, up, e.t
	}
}

// watchedLocked reports whether somebody plays the torrent: a player holds a
// lease, or something without one (an external player) read it just now.
func (s *Streamer) watchedLocked(e *entry, now time.Time) bool {
	if e.viewers > e.viewerOwners[BackgroundViewer] && now.Sub(e.limits.viewedAt) < s.leaseTTL() {
		return true
	}
	return now.Sub(e.limits.lastStreamed) < activeReadGuard
}

// restoreLimits limits again the torrents whose viewers went away without
// saying so.
func (s *Streamer) restoreLimits(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.active {
		if e.limits.downNow != e.limits.down {
			s.enforceLimitsLocked(e, now)
		}
	}
}

// torrentLimiter returns the limiter for bps, nil for none: l itself when there
// is one, as a new one would start with a full bucket.
func torrentLimiter(l *rate.Limiter, bps int64) *rate.Limiter {
	switch {
	case bps <= 0:
		return nil
	case l == nil:
		return rate.NewLimiter(rateFromBytes(bps), rateBurst(bps))
	case limiterBytes(l) != bps:
		applyLimiter(l, bps)
	}
	return l
}
