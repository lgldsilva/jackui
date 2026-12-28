package config

import (
	"log"
	"strconv"
	"sync"
)

// Warning describes a config value that is invalid: an env override that was
// ignored, or a merged value outside its allowed range. Warnings are only
// logged at boot — never fatal (turning them into errors is an owner decision,
// since it could stop a production boot).
type Warning struct {
	Name   string // env var (JACKUI_*) or yaml path (stream.readahead_mb)
	Value  string // raw value as given
	Reason string
}

const maxPort = 65535

// envWarnings collects the env overrides the apply* helpers ignore. Those
// helpers take no Config, so applyEnvLayer drains it into cfg.envWarnings;
// envApplyMu keeps concurrent Loads from mixing their warnings.
var (
	envApplyMu  sync.Mutex
	envWarnings struct {
		mu   sync.Mutex
		list []Warning
	}
)

func recordEnvWarning(name, raw, reason string) {
	envWarnings.mu.Lock()
	defer envWarnings.mu.Unlock()
	envWarnings.list = append(envWarnings.list, Warning{Name: name, Value: raw, Reason: reason})
}

func takeEnvWarnings() []Warning {
	envWarnings.mu.Lock()
	defer envWarnings.mu.Unlock()
	out := envWarnings.list
	envWarnings.list = nil
	return out
}

// applyEnvOverridesCollecting runs applyEnvOverrides and returns the env
// values it ignored as invalid.
func applyEnvOverridesCollecting(cfg *Config) []Warning {
	envApplyMu.Lock()
	defer envApplyMu.Unlock()
	takeEnvWarnings() // drop leftovers from helpers called outside a Load
	applyEnvOverrides(cfg)
	return takeEnvWarnings()
}

// Validate reports merged values outside their allowed range. It never
// mutates the config and never fails: the caller decides what to do.
func (c *Config) Validate() []Warning {
	var ws []Warning
	if c.Port < 1 || c.Port > maxPort {
		ws = append(ws, rangeWarning("port", int64(c.Port), "must be 1-65535"))
	}
	if c.SMTP.Port < 0 || c.SMTP.Port > maxPort {
		ws = append(ws, rangeWarning("smtp.port", int64(c.SMTP.Port), "must be 0 (unset) or 1-65535"))
	}
	for _, f := range c.nonNegativeFields() {
		if f.value < 0 {
			ws = append(ws, rangeWarning(f.name, f.value, "must be >= 0"))
		}
	}
	return ws
}

type namedInt struct {
	name  string
	value int64
}

func (c *Config) nonNegativeFields() []namedInt {
	s, q, e := &c.Stream, &c.DownloadsQueue, &c.External
	fields := []namedInt{
		{"stream.idle_minutes", int64(s.IdleMinutes)},
		{"stream.metadata_seconds", int64(s.MetadataSeconds)},
		{"stream.max_concurrent_transfers", int64(s.MaxConcurrentTransfers)},
		{"stream.max_cache_gb", int64(s.MaxCacheGB)},
		{"stream.cache_ttl_days", int64(s.CacheTTLDays)},
		{"stream.viewer_lease_minutes", int64(s.ViewerLeaseMinutes)},
		{"stream.stop_after_seconds", int64(s.StopAfterSeconds)},
		{"stream.max_download_rate", s.MaxDownloadRate},
		{"stream.max_upload_rate", s.MaxUploadRate},
		{"stream.readahead_mb", int64(s.ReadaheadMB)},
		{"stream.max_conns_per_torrent", int64(s.MaxConnsPerTorrent)},
		{"stream.half_open_conns", int64(s.HalfOpenConns)},
		{"stream.peers_high_water", int64(s.PeersHighWater)},
		{"stream.piece_hashers", int64(s.PieceHashers)},
		{"downloads_queue.max_active", int64(q.MaxActive)},
		{"downloads_queue.per_user_max_active", int64(q.PerUserMaxActive)},
		{"downloads_queue.max_concurrent_verify", int64(q.MaxConcurrentVerify)},
		{"downloads_queue.stall_threshold_min", int64(q.StallThresholdMin)},
		{"downloads_queue.max_stalls", int64(q.MaxStalls)},
		{"downloads_queue.aging_step_min", int64(q.AgingStepMin)},
		{"downloads_queue.aging_cap", int64(q.AgingCap)},
		{"external.max_upload_mb", int64(e.MaxUploadMB)},
		{"external.local_readahead_mb", int64(e.LocalReadaheadMB)},
		{"external.local_cache_gb", int64(e.LocalCacheGB)},
	}
	// A negative scheduled rate would silently lift the cap for that window.
	for i, b := range s.BandwidthSchedules {
		prefix := "stream.bandwidth_schedules[" + strconv.Itoa(i) + "]."
		fields = append(fields,
			namedInt{prefix + "max_download_rate", b.MaxDownloadRate},
			namedInt{prefix + "max_upload_rate", b.MaxUploadRate})
	}
	return fields
}

func rangeWarning(name string, v int64, reason string) Warning {
	return Warning{Name: name, Value: strconv.FormatInt(v, 10), Reason: reason}
}

// Warnings returns the env overrides ignored by Load, the invalid config.yaml
// values seen before defaults replaced them, and Validate's current findings
// (a value both in the file and still invalid is reported once).
func (c *Config) Warnings() []Warning {
	out := append([]Warning(nil), c.envWarnings...)
	seen := make(map[Warning]bool)
	for _, w := range append(append([]Warning(nil), c.fileWarnings...), c.Validate()...) {
		if !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
	}
	return out
}

// logWarnings logs every warning with the upper-case ERROR marker so
// logging.InferLevel maps it to ERROR in JSON mode. Values come from the
// environment, so they are %q-quoted (no log injection).
func (c *Config) logWarnings() {
	for _, w := range c.Warnings() {
		log.Printf("config: ERROR invalid value %s=%q: %s", w.Name, w.Value, w.Reason)
	}
}
