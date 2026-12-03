package config

import (
	"bytes"
	"log"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/logging"
)

func loadFresh(t *testing.T) *Config {
	t.Helper()
	// No AI auto-seed: it probes provider APIs over the network.
	t.Setenv("JACKUI_AI_ENABLED", "0")
	cfg, err := Load(filepath.Join(t.TempDir(), "config.yaml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return cfg
}

func findWarning(ws []Warning, name string) (Warning, bool) {
	for _, w := range ws {
		if w.Name == name {
			return w, true
		}
	}
	return Warning{}, false
}

func TestLoadWarnsAboutInvalidNumericEnv(t *testing.T) {
	cases := []struct {
		name, raw, reason string
	}{
		{"JACKUI_DL_MAX_ACTIVE", "abc", "not an integer"},
		{"JACKUI_DL_MAX_STALLS", "-1", "must be >= 0"},
		{"JACKUI_MAX_UPLOAD_MB", "0", "must be > 0"},
		{"JACKUI_STREAM_DOWN_MBPS", "fast", "not an integer"},
		{"JACKUI_STREAM_UP_MBPS", "-5", "must be >= 0"},
		{"JACKUI_STREAM_DOWN_MBPS", "99999999999999", "too large"},
		{"JACKUI_PORT", "http", "not an integer"},
		{"JACKUI_STREAM_MAX_GB", "-3", "must be >= 0"},
	}
	for _, tc := range cases {
		t.Run(tc.name+"="+tc.raw, func(t *testing.T) {
			defaults := loadFresh(t)
			t.Setenv(tc.name, tc.raw)
			cfg := loadFresh(t)
			w, ok := findWarning(cfg.Warnings(), tc.name)
			if !ok {
				t.Fatalf("no warning for %s=%q; got %+v", tc.name, tc.raw, cfg.Warnings())
			}
			if w.Value != tc.raw || !strings.Contains(w.Reason, tc.reason) {
				t.Fatalf("warning = %+v, want value %q and reason containing %q", w, tc.raw, tc.reason)
			}
			// The invalid value is still ignored (unchanged behaviour).
			// Never print the whole Config: it can hold secrets from the env.
			if cfg.Stream.MaxDownloadRate != defaults.Stream.MaxDownloadRate ||
				cfg.DownloadsQueue.MaxActive != defaults.DownloadsQueue.MaxActive ||
				cfg.Port != defaults.Port {
				t.Fatalf("invalid env value was applied: rate=%d/%d active=%d/%d port=%d/%d",
					cfg.Stream.MaxDownloadRate, defaults.Stream.MaxDownloadRate,
					cfg.DownloadsQueue.MaxActive, defaults.DownloadsQueue.MaxActive,
					cfg.Port, defaults.Port)
			}
		})
	}
}

func TestLoadValidEnvHasNoWarnings(t *testing.T) {
	t.Setenv("JACKUI_PORT", "9000")
	t.Setenv("JACKUI_DL_MAX_ACTIVE", "5")
	t.Setenv("JACKUI_MAX_UPLOAD_MB", "64")
	t.Setenv("JACKUI_STREAM_DOWN_MBPS", "10")
	cfg := loadFresh(t)
	if ws := cfg.Warnings(); len(ws) != 0 {
		t.Fatalf("unexpected warnings: %+v", ws)
	}
	if cfg.Port != 9000 || cfg.DownloadsQueue.MaxActive != 5 ||
		cfg.External.MaxUploadMB != 64 || cfg.Stream.MaxDownloadRate != 10*1024*1024 {
		t.Fatalf("valid env not applied: port=%d active=%d upload=%d rate=%d",
			cfg.Port, cfg.DownloadsQueue.MaxActive, cfg.External.MaxUploadMB, cfg.Stream.MaxDownloadRate)
	}
}

func TestValidateFlagsOutOfRangeValues(t *testing.T) {
	cfg := defaultConfig()
	if ws := cfg.Validate(); len(ws) != 0 {
		t.Fatalf("default config should validate clean, got %+v", ws)
	}
	cases := []struct {
		field  string
		mutate func(*Config)
		value  string
	}{
		{"port", func(c *Config) { c.Port = 0 }, "0"},
		{"port", func(c *Config) { c.Port = 70000 }, "70000"},
		{"smtp.port", func(c *Config) { c.SMTP.Port = 65536 }, "65536"},
		{"stream.readahead_mb", func(c *Config) { c.Stream.ReadaheadMB = -1 }, "-1"},
		{"stream.max_download_rate", func(c *Config) { c.Stream.MaxDownloadRate = -2 }, "-2"},
		{"downloads_queue.max_active", func(c *Config) { c.DownloadsQueue.MaxActive = -4 }, "-4"},
		{"external.local_cache_gb", func(c *Config) { c.External.LocalCacheGB = -1 }, "-1"},
	}
	for _, tc := range cases {
		t.Run(tc.field+"="+tc.value, func(t *testing.T) {
			c := defaultConfig()
			tc.mutate(c)
			w, ok := findWarning(c.Validate(), tc.field)
			if !ok || w.Value != tc.value || w.Reason == "" {
				t.Fatalf("Validate() = %+v, want a %s warning with value %s", c.Validate(), tc.field, tc.value)
			}
		})
	}
}

func TestValidateAllowsUnsetSMTPPort(t *testing.T) {
	c := defaultConfig()
	c.SMTP.Port = 0
	if _, ok := findWarning(c.Validate(), "smtp.port"); ok {
		t.Fatal("smtp.port 0 (unset) must not warn")
	}
}

func TestLoadLogsWarningsAtErrorLevelQuoted(t *testing.T) {
	var buf bytes.Buffer
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(prevOut); log.SetFlags(prevFlags) })

	t.Setenv("JACKUI_DL_AGING_CAP", "1\nINFO forged line")
	loadFresh(t)

	var line string
	for _, l := range strings.Split(buf.String(), "\n") {
		if strings.Contains(l, "JACKUI_DL_AGING_CAP") {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("no log line for JACKUI_DL_AGING_CAP; log:\n%s", buf.String())
	}
	if !strings.Contains(line, `"1\nINFO forged line"`) {
		t.Fatalf("raw value not %%q-quoted on one line: %q", line)
	}
	if got := logging.InferLevel(line); got != slog.LevelError {
		t.Fatalf("InferLevel(%q) = %v, want ERROR", line, got)
	}
}

func TestEnvWarningsDoNotLeakBetweenLoads(t *testing.T) {
	t.Setenv("JACKUI_DL_MAX_ACTIVE", "abc")
	loadFresh(t)
	t.Setenv("JACKUI_DL_MAX_ACTIVE", "")
	if ws := loadFresh(t).Warnings(); len(ws) != 0 {
		t.Fatalf("warnings leaked from a previous Load: %+v", ws)
	}
}
