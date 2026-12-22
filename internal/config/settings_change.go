package config

import (
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
)

// settingsMu serializes whole settings changes. cfgMu alone is not enough: with
// two changes interleaved, one could validate against a value the other is about
// to replace, or undo the other's successful save when its own fails.
var settingsMu sync.Mutex

// LockSettings starts a settings change; call the result to end it. Every runtime
// writer holds it from reading the current values until the change is live. Read
// the request body first: a slow client must not hold it.
func LockSettings() (unlock func()) {
	settingsMu.Lock()
	return settingsMu.Unlock
}

// UpdateAndSave runs mutate on the live config and persists it, under a lock
// taken with LockSettings. mutate returns how to undo its own changes, used when
// the save fails: a value that is not on disk must not stay in memory, where the
// workers or the next save would pick it up.
func (c *Config) UpdateAndSave(path string, mutate func(*Config) (undo func(*Config))) error {
	var undo func(*Config)
	c.Update(func(c *Config) { undo = mutate(c) })
	err := c.Save(path)
	if err != nil {
		c.Update(undo)
	}
	return err
}

// The Env*Managed functions report whether Load takes a setting from the env var
// name. Such a setting can be changed at runtime, but the env wins again on the
// next restart. A value Load ignores as invalid manages nothing.

// EnvIntManaged is for settings read with applyEnvInt.
func EnvIntManaged(name string) bool {
	n, err := strconv.Atoi(os.Getenv(name))
	return err == nil && n >= 0
}

// EnvRateManaged is for settings read with applyEnvInt64MB.
func EnvRateManaged(name string) bool {
	n, err := strconv.ParseInt(os.Getenv(name), 10, 64)
	return err == nil && n >= 0 && n <= math.MaxInt64/mib
}

// EnvTextManaged is for settings any non-empty value overrides.
func EnvTextManaged(name string) bool { return os.Getenv(name) != "" }

// EnvFlagManaged is for flags the environment can only turn on.
func EnvFlagManaged(name string) bool {
	v := os.Getenv(name)
	return v == "1" || strings.EqualFold(v, "true")
}

// EnvHLSRenditionsManaged is for JACKUI_HLS_MEDIA_RENDITIONS, which is
// case-sensitive, unlike the queue flags.
func EnvHLSRenditionsManaged(name string) bool {
	v := os.Getenv(name)
	return v == "1" || v == "true"
}
