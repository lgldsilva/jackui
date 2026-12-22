package streamer

import (
	"context"
	"log"

	"github.com/anacrolix/torrent/metainfo"
	"golang.org/x/time/rate"
)

// TorrentLimits returns the rate limits of one torrent in bytes per second, 0
// being none. They apply on top of the global ones.
type TorrentLimits func(ctx context.Context, infoHash string) (down, up int64, err error)

// SetTorrentLimits wires where the limits are stored and applies them to the
// torrents already running: the seeds resumed at boot start before the stores.
func (s *Streamer) SetTorrentLimits(source TorrentLimits) {
	s.limitsMu.Lock()
	s.torrentLimits = source
	s.limitsMu.Unlock()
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
// them. When they cannot be read the torrent keeps the ones it has.
func (s *Streamer) ApplyTorrentLimits(hash metainfo.Hash) {
	// Held across the read: of two changes in a row the last one read must also
	// be the last one applied.
	s.limitsMu.Lock()
	defer s.limitsMu.Unlock()
	if s.torrentLimits == nil || !s.IsActive(hash) {
		return
	}
	ctx, cancel := dbCtx()
	defer cancel()
	down, up, err := s.torrentLimits(ctx, hash.HexString())
	if err != nil {
		log.Printf("streamer: rate limits of torrent %s not applied: %v", hash.HexString(), err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.active[hash]; ok {
		e.t.SetRateLimiters(torrentLimiter(down), torrentLimiter(up))
		e.downLimit, e.upLimit = down, up
	}
}

func torrentLimiter(bps int64) *rate.Limiter {
	if bps <= 0 {
		return nil
	}
	return rate.NewLimiter(rateFromBytes(bps), rateBurst(bps))
}
