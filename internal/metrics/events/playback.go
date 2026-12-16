package events

import (
	"math"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var playbackSeconds = promauto.NewHistogramVec(prometheus.HistogramOpts{
	Name:    "jackui_player_delay_seconds",
	Help:    "Browser-reported time to first playing event or duration of a completed buffering interval.",
	Buckets: []float64{.1, .25, .5, 1, 2, 4, 8, 15, 30, 60, 120, 300, 900},
}, []string{"event", "transport"})

// ObservePlayback accepts only bounded measurements, never arbitrary client labels.
func ObservePlayback(event, transport string, ms float64) bool {
	if event != "first_frame" && event != "buffer" {
		return false
	}
	switch transport {
	case "direct", "hls", "progressive":
	default:
		return false
	}
	if math.IsNaN(ms) || ms < 0 || ms > 900000 {
		return false
	}
	playbackSeconds.WithLabelValues(event, transport).Observe(ms / 1000)
	return true
}
