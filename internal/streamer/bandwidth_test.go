package streamer

import (
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/config"
)

func bandwidthConfig() *config.Config {
	cfg := &config.Config{}
	cfg.Stream.MaxDownloadRate, cfg.Stream.MaxUploadRate = 1000, 200
	cfg.Stream.BandwidthSchedules = []config.BandwidthSchedule{
		{TimeRange: "08:00-18:00", MaxDownloadRate: 50, MaxUploadRate: 10},
		{TimeRange: "12:00-13:00", MaxDownloadRate: 7, MaxUploadRate: 7}, // shadowed: first match wins
	}
	return cfg
}

func at(hour int) time.Time { return time.Date(2026, 6, 9, hour, 0, 0, 0, time.Local) }

func wantLive(t *testing.T, s *Streamer, down, up int64) {
	t.Helper()
	if d, u := s.RateLimits(); d != down || u != up {
		t.Errorf("live limits = %d/%d, want %d/%d", d, u, down, up)
	}
}

// Regression: a base changed inside a window used to end up on the live
// limiters, and the scheduler kept it there because its own target was unchanged.
func TestApplyBandwidth_WindowHoldsUntilItEnds(t *testing.T) {
	s, cfg := NewForTesting(), bandwidthConfig()

	want := Bandwidth{BaseDown: 1000, BaseUp: 200, Down: 50, Up: 10, Window: "08:00-18:00"}
	if got := s.ApplyBandwidth(cfg, at(12)); got != want {
		t.Fatalf("in window = %+v, want %+v", got, want)
	}
	wantLive(t, s, 50, 10)

	cfg.Update(func(c *config.Config) { c.Stream.MaxDownloadRate = 3000 })
	if got := s.ApplyBandwidth(cfg, at(12)); got.BaseDown != 3000 || got.Down != 50 {
		t.Errorf("base changed in window = %+v", got)
	}
	wantLive(t, s, 50, 10)

	if got := s.ApplyBandwidth(cfg, at(23)); got.Window != "" || got.Down != 3000 || got.Up != 200 {
		t.Errorf("after window = %+v", got)
	}
	wantLive(t, s, 3000, 200)
}

func TestApplyBandwidth_RestoresLimitsChangedBehindItsBack(t *testing.T) {
	s, cfg := NewForTesting(), bandwidthConfig()
	s.ApplyBandwidth(cfg, at(12))
	s.SetRateLimits(9999, 9999)
	s.ApplyBandwidth(cfg, at(12))
	wantLive(t, s, 50, 10)
}

func TestResolveBandwidth_NormalizesHandEditedValues(t *testing.T) {
	st := config.StreamConfig{
		MaxDownloadRate: -5, MaxUploadRate: 1 << 62,
		BandwidthSchedules: []config.BandwidthSchedule{{TimeRange: "00:00-01:00", MaxDownloadRate: -1, MaxUploadRate: 0}},
	}
	if got := ResolveBandwidth(st, at(5)); got.Down != 0 || got.Up != MaxRateLimit || got.BaseUp != MaxRateLimit {
		t.Errorf("base = %+v", got)
	}
	if got := ResolveBandwidth(st, at(0)); got.Down != 0 || got.Up != 0 || got.Window == "" {
		t.Errorf("window = %+v", got)
	}
}
