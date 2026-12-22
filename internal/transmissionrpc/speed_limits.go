package transmissionrpc

import (
	"github.com/anacrolix/torrent/metainfo"
	"github.com/lgldsilva/jackui/internal/streamer"
)

const bytesPerKB = 1000

// SetRateLimitSaver wires the persisted base limits. Without it a limit set over
// RPC reaches only the live limiters: lost on restart, invisible in Settings and
// overwritten by the bandwidth scheduler.
func (h *Handler) SetRateLimitSaver(save func(down, up *int64) error) { h.saveRateLimits = save }

// SetRateLimitReader wires the read side of SetRateLimitSaver. Without it the
// live limiters are reported.
func (h *Handler) SetRateLimitReader(read func() (down, up int64)) { h.readRateLimits = read }

// rateLimits returns the global caps in bytes/sec (0 = unlimited).
func (h *Handler) rateLimits() (down, up int64) {
	switch {
	case h.readRateLimits != nil:
		return h.readRateLimits()
	case h.streamer != nil:
		return h.streamer.RateLimits()
	}
	return 0, 0
}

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
	h.limitMu.Lock()
	defer h.limitMu.Unlock()
	down, up := h.rateLimits()
	limitDown, newDown := speedChange(args, keySpeedLimitDown, keySpeedLimitDownEn, down, h.offDown)
	limitUp, newUp := speedChange(args, keySpeedLimitUp, keySpeedLimitUpEn, up, h.offUp)
	if err := h.setRateLimits(newDown, newUp); err != nil {
		return err
	}
	h.offDown, h.offUp = limitDown, limitUp
	return nil
}

// speedChange resolves one direction. Transmission keeps a limit and its enabled
// flag apart, JackUI a single cap where 0 means off: cur is that cap and off the
// limit remembered while it is 0. An omitted field changes nothing, so a limit
// alone does not switch a disabled direction on. change is nil when the cap stays.
func speedChange(args map[string]interface{}, key, enabledKey string, cur, off int64) (limit int64, change *int64) {
	limit = cur
	if cur == 0 {
		limit = off
	}
	if v := parseKbps(args, key); v > 0 {
		limit = v
	}
	enabled := cur > 0
	if b, ok := args[enabledKey].(bool); ok {
		enabled = b
	}
	target := int64(0)
	if enabled {
		target = limit
	}
	if target == cur {
		return limit, nil
	}
	return limit, &target
}

// putSpeedLimits reports the caps as the spec's kB/s limits and enabled flags.
func (h *Handler) putSpeedLimits(out map[string]interface{}) {
	h.limitMu.Lock()
	defer h.limitMu.Unlock()
	down, up := h.rateLimits()
	out[keySpeedLimitDown], out[keySpeedLimitDownEn] = reportSpeed(down, h.offDown)
	out[keySpeedLimitUp], out[keySpeedLimitUpEn] = reportSpeed(up, h.offUp)
}

func reportSpeed(cur, off int64) (kBps int64, enabled bool) {
	if cur == 0 {
		return off / bytesPerKB, false
	}
	// An enabled limit of 0 would read as "no transfer at all".
	return max(cur/bytesPerKB, 1), true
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

// peerLimit is the connection limit of a torrent; the zero hash gives the
// configured per-torrent default.
func (h *Handler) peerLimit(hash metainfo.Hash) int {
	if h.streamer == nil {
		return 50
	}
	return h.streamer.PeerLimit(hash)
}
