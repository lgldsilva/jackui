package transmissionrpc

import "github.com/lgldsilva/jackui/internal/streamer"

const bytesPerKB = 1000

// SetRateLimitSaver wires the persisted base limits. Without it a limit set over
// RPC reaches only the live limiters: lost on restart, invisible in Settings and
// overwritten by the bandwidth scheduler.
func (h *Handler) SetRateLimitSaver(save func(down, up *int64) error) { h.saveRateLimits = save }

// setRateLimits changes the global caps in bytes/sec (0 = unlimited); a nil
// direction keeps its value.
func (h *Handler) setRateLimits(down, up *int64) error {
	if h.streamer == nil || (down == nil && up == nil) {
		return nil
	}
	if h.saveRateLimits != nil {
		return h.saveRateLimits(down, up)
	}
	curDown, curUp := h.streamer.RateLimits()
	if down != nil {
		curDown = *down
	}
	if up != nil {
		curUp = *up
	}
	h.streamer.SetRateLimits(curDown, curUp)
	return nil
}

func (h *Handler) applySessionSpeedLimits(args map[string]interface{}) error {
	return h.setRateLimits(
		sessionSpeedLimit(args, keySpeedLimitDown, keySpeedLimitDownEn),
		sessionSpeedLimit(args, keySpeedLimitUp, keySpeedLimitUpEn),
	)
}

// sessionSpeedLimit reads one direction of a session-set: explicitly disabled →
// 0 (unlimited), a positive value → that cap, anything else → nil (unchanged).
func sessionSpeedLimit(args map[string]interface{}, key, enabledKey string) *int64 {
	if enabled, ok := args[enabledKey].(bool); ok && !enabled {
		return new(int64)
	}
	return positiveKbps(args, key)
}

func positiveKbps(args map[string]interface{}, key string) *int64 {
	if v := parseKbps(args, key); v > 0 {
		return &v
	}
	return nil
}

// parseKbps reads a Transmission speed (kB/s, 1000 bytes: the speed-bytes unit
// session-get announces) as bytes/sec.
func parseKbps(args map[string]interface{}, key string) int64 {
	v, ok := args[key].(float64)
	if !ok {
		return 0
	}
	// Beyond the cap the integer product could wrap into a plausible value;
	// one above it is refused by the saver instead.
	if v > float64(streamer.MaxRateLimit) {
		return streamer.MaxRateLimit + 1
	}
	return int64(v) * bytesPerKB
}
