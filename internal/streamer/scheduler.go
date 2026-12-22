package streamer

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/lgldsilva/jackui/internal/config"
)

// InTimeRange checks whether the current time falls inside a time_range like "08:00-18:00".
// Supports ranges that wrap around midnight, e.g. "22:00-06:00".
func InTimeRange(now time.Time, rangeStr string) bool {
	parts := strings.Split(rangeStr, "-")
	if len(parts) != 2 {
		return false
	}
	startStr, endStr := parts[0], parts[1]

	sh, sm, err1 := parseHourMin(startStr)
	eh, em, err2 := parseHourMin(endStr)
	if err1 != nil || err2 != nil {
		return false
	}

	// Time of day in minutes
	currentMinutes := now.Hour()*60 + now.Minute()
	startMinutes := sh*60 + sm
	endMinutes := eh*60 + em

	if startMinutes <= endMinutes {
		return currentMinutes >= startMinutes && currentMinutes <= endMinutes
	} else {
		// Range crosses midnight (e.g. 22:00-06:00)
		return currentMinutes >= startMinutes || currentMinutes <= endMinutes
	}
}

func parseHourMin(s string) (int, int, error) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("invalid time format")
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return 0, 0, fmt.Errorf("invalid time digits")
	}
	if h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, fmt.Errorf("invalid time values")
	}
	return h, m, nil
}

// StartBandwidthScheduler starts the background periodic loop that applies the time-based bandwidth limit rules.
func StartBandwidthScheduler(ctx context.Context, s *Streamer, cfg *config.Config) {
	if s == nil || len(cfg.Stream.BandwidthSchedules) == 0 {
		return
	}
	go runBandwidthScheduler(ctx, s, cfg)
}

func runBandwidthScheduler(ctx context.Context, s *Streamer, cfg *config.Config) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	// A boot inside a window must not run on the base limits until the first tick.
	s.ApplyBandwidth(cfg, time.Now())
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.ApplyBandwidth(cfg, time.Now())
		}
	}
}
