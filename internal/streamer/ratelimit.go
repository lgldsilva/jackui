package streamer

import (
	"github.com/anacrolix/torrent"
	"golang.org/x/time/rate"
)

// RateLimits exposes the configured global bandwidth caps in bytes/sec.
// A value of 0 means unlimited.
func (s *Streamer) RateLimits() (down, up int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return limiterBytes(s.dlLimiter), limiterBytes(s.upLimiter)
}

// SetRateLimits updates the global download/upload bandwidth caps in bytes/sec.
// 0 = unlimited. Takes effect immediately — anacrolix re-reads the limiter on
// every chunk transfer.
func (s *Streamer) SetRateLimits(down, up int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	applyLimiter(s.dlLimiter, down)
	applyLimiter(s.upLimiter, up)
	s.cfg.MaxDownloadRate = down
	s.cfg.MaxUploadRate = up
}

// rateFromBytes converts a bytes/sec setting into a rate.Limit suitable for
// the anacrolix limiter. 0 means unlimited (rate.Inf).
func rateFromBytes(bps int64) rate.Limit {
	if bps <= 0 {
		return rate.Inf
	}
	return rate.Limit(bps)
}

// minRateBurst is what a limiter's bucket always holds, whatever the limit.
// anacrolix sizes a request or a read by the burst it finds and charges it
// later, when SetRateLimits may have changed the limiter: the burst must never
// fall below the largest one in progress. For uploads that is what a connection
// may have queued (MaxAllocPeerRequestDataPerConn, set from this constant);
// reads are of 128 KiB at most.
const minRateBurst = 1 << 20

// rateBurst picks a burst (token bucket size) for the given limit: ~250 ms
// worth of bytes, at least minRateBurst. The average rate stays the limit.
func rateBurst(bps int64) int {
	return max(minRateBurst, int(bps/4))
}

// newRateLimiters gives the client always-on limiters, so the caps can change
// at runtime. anacrolix only reads the pointers at client construction, so
// updating the same instances is the only way to change them without a restart.
func newRateLimiters(tcfg *torrent.ClientConfig, down, up int64) (dl, ul *rate.Limiter) {
	dl = rate.NewLimiter(rateFromBytes(down), rateBurst(down))
	ul = rate.NewLimiter(rateFromBytes(up), rateBurst(up))
	tcfg.DownloadRateLimiter, tcfg.UploadRateLimiter = dl, ul
	tcfg.MaxAllocPeerRequestDataPerConn = minRateBurst
	return dl, ul
}

// applyLimiter updates an existing limiter in place — anacrolix reads it on
// every chunk so the change is visible immediately. Setting bps<=0 means
// unlimited (rate.Inf, large burst).
func applyLimiter(l *rate.Limiter, bps int64) {
	if l == nil {
		return
	}
	if bps <= 0 {
		l.SetLimit(rate.Inf)
		l.SetBurst(rateBurst(0))
		return
	}
	l.SetLimit(rate.Limit(bps))
	l.SetBurst(rateBurst(bps))
}

// limiterBytes converts a limiter's current limit back to bytes/sec. Returns
// 0 when the limit is rate.Inf (unlimited).
func limiterBytes(l *rate.Limiter) int64 {
	if l == nil {
		return 0
	}
	lim := l.Limit()
	if lim == rate.Inf {
		return 0
	}
	return int64(lim)
}
