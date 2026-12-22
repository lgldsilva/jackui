package streamer

import (
	"log"
	"time"

	"github.com/lgldsilva/jackui/internal/config"
)

// MaxRateLimit is the highest accepted bandwidth cap (1 TiB/s). Above it a value
// is a typo or a unit mistake, not a limit.
const MaxRateLimit int64 = 1 << 40

// Bandwidth is the pair of global caps in bytes/sec (0 = unlimited): the base
// the user configured and the one in force, which differs from it only while a
// scheduled window is active.
type Bandwidth struct {
	BaseDown, BaseUp int64
	Down, Up         int64
	// Window is the time range of the active schedule, "" when none is.
	Window string
}

// ResolveBandwidth computes the caps for now from the persisted settings.
func ResolveBandwidth(st config.StreamConfig, now time.Time) Bandwidth {
	b := Bandwidth{BaseDown: clampRate(st.MaxDownloadRate), BaseUp: clampRate(st.MaxUploadRate)}
	b.Down, b.Up = b.BaseDown, b.BaseUp
	for _, sched := range st.BandwidthSchedules {
		if InTimeRange(now, sched.TimeRange) {
			b.Window = sched.TimeRange
			b.Down, b.Up = clampRate(sched.MaxDownloadRate), clampRate(sched.MaxUploadRate)
			break
		}
	}
	return b
}

// clampRate normalizes a hand-edited config.yaml value the way the limiter
// reads it (negative = unlimited), so stored and live caps stay comparable.
func clampRate(bps int64) int64 {
	return min(max(bps, 0), MaxRateLimit)
}

// ApplyBandwidth makes the live limiters match the persisted settings. It is the
// only path from config to limiters: the scheduler tick and every settings save
// go through it, and the snapshot is taken under bandwidthMu so a tick that read
// the older settings can never overwrite a newer save.
func (s *Streamer) ApplyBandwidth(cfg *config.Config, now time.Time) Bandwidth {
	s.bandwidthMu.Lock()
	defer s.bandwidthMu.Unlock()
	b := ResolveBandwidth(cfg.StreamSnapshot(), now)
	if down, up := s.RateLimits(); down == b.Down && up == b.Up {
		return b
	}
	s.SetRateLimits(b.Down, b.Up)
	log.Printf("[Bandwidth] limits set to download=%d B/s, upload=%d B/s (window %q)", b.Down, b.Up, b.Window)
	return b
}
