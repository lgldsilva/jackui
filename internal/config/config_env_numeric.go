package config

import (
	"math"
	"os"
	"strconv"
)

// Numeric env overrides. Every invalid value is ignored (the current value or
// default is kept, as before) and recorded via recordEnvWarning so Load logs it.

// applyEnvInt sets *target from a non-negative env int and reports whether it
// did. An invalid or negative value is ignored (keeps the current value) and
// recorded as a boot warning.
func applyEnvInt(target *int, name string) bool {
	n, ok := envInt(name)
	if !ok {
		return false
	}
	if n < 0 {
		recordEnvWarning(name, os.Getenv(name), "must be >= 0; ignored")
		return false
	}
	*target = n
	return true
}

// applyEnvPositiveInt sets *target from a strictly-positive env int. A 0,
// negative or non-numeric value is ignored (keeps the current value/default)
// and recorded as a boot warning.
func applyEnvPositiveInt(target *int, name string) {
	if n, ok := envInt(name); ok {
		if n <= 0 {
			recordEnvWarning(name, os.Getenv(name), "must be > 0; ignored")
			return
		}
		*target = n
	}
}

const (
	mib = 1024 * 1024

	envStreamDownMBps = "JACKUI_STREAM_DOWN_MBPS"
	envStreamUpMBps   = "JACKUI_STREAM_UP_MBPS"
)

// applyEnvInt64MB sets *target (bytes) from a non-negative env int in MB.
func applyEnvInt64MB(target *int64, name string) {
	n, ok := envInt(name)
	switch {
	case !ok:
	case n < 0:
		recordEnvWarning(name, os.Getenv(name), "must be >= 0; ignored")
	case int64(n) > math.MaxInt64/mib:
		recordEnvWarning(name, os.Getenv(name), "too large; ignored")
	default:
		*target = int64(n) * mib
	}
}

// StreamRateEnvManaged reports which bandwidth caps the environment sets. Load
// overlays those on config.yaml, so a change saved at runtime only lasts until
// the next restart. An invalid value is ignored by Load and manages nothing.
func StreamRateEnvManaged() (down, up bool) {
	managed := func(name string) bool {
		n, err := strconv.ParseInt(os.Getenv(name), 10, 64)
		return err == nil && n >= 0 && n <= math.MaxInt64/mib
	}
	return managed(envStreamDownMBps), managed(envStreamUpMBps)
}

// envInt reads an integer env var. Returns (0,false) when absent or invalid;
// an invalid value is recorded as a boot warning.
func envInt(name string) (int, bool) {
	v := os.Getenv(name)
	if v == "" {
		return 0, false
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		recordEnvWarning(name, v, "not an integer; ignored")
		return 0, false
	}
	return n, true
}
