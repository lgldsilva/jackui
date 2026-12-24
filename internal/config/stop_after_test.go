package config

import "testing"

// stream.stop_after_seconds / JACKUI_STOP_AFTER_SECONDS: how long a
// stream-only torrent may linger after its last viewer left — dropped once
// this many seconds have passed since its last viewer left AND since its
// last read; a read restarts the count. 0 → 60 default; negatives fall back
// to the default and are reported by Warnings; below-floor values are VALID
// config (the streamer raises them to the read guard), so they never warn.

func TestApplyEnvOverrides_StopAfterSeconds(t *testing.T) {
	cfg := &Config{}
	t.Setenv("JACKUI_STOP_AFTER_SECONDS", "90")
	applyEnvOverrides(cfg)
	if cfg.Stream.StopAfterSeconds != 90 {
		t.Fatalf("StopAfterSeconds = %d, want 90", cfg.Stream.StopAfterSeconds)
	}
}

func TestApplyEnvOverrides_StopAfterSeconds_Default(t *testing.T) {
	// envInt treats "" as unset — this isolates the test from an inherited
	// override so only the default pass can fill the value.
	t.Setenv("JACKUI_STOP_AFTER_SECONDS", "")
	cfg := &Config{}
	applyEnvOverrides(cfg)
	if cfg.Stream.StopAfterSeconds != 60 {
		t.Fatalf("StopAfterSeconds = %d, want 60 (default applied)", cfg.Stream.StopAfterSeconds)
	}
}

func TestApplyEnvOverrides_StopAfterSeconds_NegativeIgnored(t *testing.T) {
	cfg := &Config{}
	t.Setenv("JACKUI_STOP_AFTER_SECONDS", "-5")
	applyEnvOverrides(cfg)
	// The negative binding is ignored AND the default pass runs in the same
	// chain, so the end state is the 60-second default.
	if cfg.Stream.StopAfterSeconds != 60 {
		t.Fatalf("StopAfterSeconds = %d, want 60 (negative ignored → default applied)", cfg.Stream.StopAfterSeconds)
	}
}

// Load captures Validate() BEFORE the env-default pass, so the warning names
// the -1 the operator wrote even though the value ends up as 60 (same
// mechanism as downloads_queue.max_active: -4 → 3).
func TestLoadWarnsAboutNegativeStopAfterSecondsReplacedByDefault(t *testing.T) {
	t.Setenv("JACKUI_STOP_AFTER_SECONDS", "") // isolate from an inherited override
	cfg := loadYAML(t, "stream:\n  stop_after_seconds: -1\n")
	if cfg.Stream.StopAfterSeconds != 60 {
		t.Fatalf("StopAfterSeconds = %d, want 60 (negative file value → default)", cfg.Stream.StopAfterSeconds)
	}
	// Exactly one warning must name the field — no duplicates from Validate
	// running both before and after the default pass.
	n := 0
	for _, w := range cfg.Warnings() {
		if w.Name == "stream.stop_after_seconds" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("stream.stop_after_seconds warned %d times, want once: %+v", n, cfg.Warnings())
	}
	w, ok := findWarning(cfg.Warnings(), "stream.stop_after_seconds")
	if !ok || w.Value != "-1" {
		t.Fatalf("want stream.stop_after_seconds=-1 warning, got %+v", cfg.Warnings())
	}
}

func TestLoadWarnsAboutNegativeStopAfterSecondsEnv(t *testing.T) {
	t.Setenv("JACKUI_STOP_AFTER_SECONDS", "-7")
	cfg := loadYAML(t, "")
	if cfg.Stream.StopAfterSeconds != 60 {
		t.Fatalf("StopAfterSeconds = %d, want 60 (negative env → default)", cfg.Stream.StopAfterSeconds)
	}
	// Exactly one warning must name the env var — the ignored binding, not a
	// second Validate finding (60 is valid).
	n := 0
	for _, w := range cfg.Warnings() {
		if w.Name == "JACKUI_STOP_AFTER_SECONDS" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("JACKUI_STOP_AFTER_SECONDS warned %d times, want once: %+v", n, cfg.Warnings())
	}
	w, ok := findWarning(cfg.Warnings(), "JACKUI_STOP_AFTER_SECONDS")
	if !ok || w.Value != "-7" {
		t.Fatalf("want JACKUI_STOP_AFTER_SECONDS=-7 warning, got %+v", cfg.Warnings())
	}
}

// Same rule against a NON-empty file: the negative env override is ignored and
// reported, and the FILE value (90) stays — it must not fall through to the
// default (60) nor be overwritten by the rejected binding.
func TestLoadWarnsAboutNegativeStopAfterSecondsEnvKeepsFileValue(t *testing.T) {
	t.Setenv("JACKUI_STOP_AFTER_SECONDS", "-7")
	cfg := loadYAML(t, "stream:\n  stop_after_seconds: 90\n")
	if cfg.Stream.StopAfterSeconds != 90 {
		t.Fatalf("StopAfterSeconds = %d, want 90 (negative env ignored → file value kept)", cfg.Stream.StopAfterSeconds)
	}
	n := 0
	for _, w := range cfg.Warnings() {
		if w.Name == "JACKUI_STOP_AFTER_SECONDS" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("JACKUI_STOP_AFTER_SECONDS warned %d times, want once: %+v", n, cfg.Warnings())
	}
	w, ok := findWarning(cfg.Warnings(), "JACKUI_STOP_AFTER_SECONDS")
	if !ok || w.Value != "-7" {
		t.Fatalf("want JACKUI_STOP_AFTER_SECONDS=-7 warning, got %+v", cfg.Warnings())
	}
}

// Below-floor is a valid choice: the streamer raises it to the read guard, so
// Load must accept it silently.
func TestLoadStopAfterSecondsBelowFloorIsNotAWarning(t *testing.T) {
	t.Setenv("JACKUI_STOP_AFTER_SECONDS", "") // isolate from an inherited override
	cfg := loadYAML(t, "stream:\n  stop_after_seconds: 45\n")
	if cfg.Stream.StopAfterSeconds != 45 {
		t.Fatalf("StopAfterSeconds = %d, want 45 (kept verbatim in config)", cfg.Stream.StopAfterSeconds)
	}
	if ws := cfg.Warnings(); len(ws) != 0 {
		t.Fatalf("below-floor stop_after_seconds must not warn, got %+v", ws)
	}
}

func TestActiveEnvOverrides_ReportsStopAfterSeconds(t *testing.T) {
	t.Setenv("JACKUI_STOP_AFTER_SECONDS", "90")
	out := ActiveEnvOverrides()
	if out["JACKUI_STOP_AFTER_SECONDS"] != "90" {
		t.Fatalf("expected stop-after env key reported, got %q", out["JACKUI_STOP_AFTER_SECONDS"])
	}
}
