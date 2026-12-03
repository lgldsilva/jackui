package config

import "testing"

func TestApplyDownloadsQueueEnv_Defaults(t *testing.T) {
	cfg := &Config{}
	applyDownloadsQueueEnv(cfg)
	q := cfg.DownloadsQueue
	if q.MaxActive != 3 || q.StallThresholdMin != 30 || q.MaxStalls != 3 || q.AgingStepMin != 60 || q.AgingCap != 150 {
		t.Fatalf("unexpected defaults: %+v", q)
	}
	if q.MaxConcurrentVerify != 1 {
		t.Errorf("max_concurrent_verify should default to 1 (disk-safe), got %d", q.MaxConcurrentVerify)
	}
	if q.PerUserMaxActive != 0 {
		t.Errorf("per-user limit should default to 0 (unlimited), got %d", q.PerUserMaxActive)
	}
	if q.RotationEnabled {
		t.Error("rotation should default to disabled")
	}
}

func TestApplyDownloadsQueueEnv_PerUserMax(t *testing.T) {
	t.Setenv("JACKUI_DL_PER_USER_MAX", "2")
	cfg := &Config{}
	applyDownloadsQueueEnv(cfg)
	if cfg.DownloadsQueue.PerUserMaxActive != 2 {
		t.Fatalf("expected per-user max 2 from env, got %d", cfg.DownloadsQueue.PerUserMaxActive)
	}
}

func TestApplyDownloadsQueueEnv_NegativePerUserClampsToZero(t *testing.T) {
	t.Setenv("JACKUI_DL_PER_USER_MAX", "") // ensure env doesn't override the YAML value
	cfg := &Config{DownloadsQueue: DownloadsQueueConfig{PerUserMaxActive: -5}}
	applyDownloadsQueueEnv(cfg)
	if cfg.DownloadsQueue.PerUserMaxActive != 0 {
		t.Errorf("negative per-user max should clamp to 0, got %d", cfg.DownloadsQueue.PerUserMaxActive)
	}
}

func TestApplyDownloadsQueueEnv_Overrides(t *testing.T) {
	t.Setenv("JACKUI_DL_MAX_ACTIVE", "5")
	t.Setenv("JACKUI_DL_MAX_CONCURRENT_VERIFY", "2")
	t.Setenv("JACKUI_DL_STALL_MIN", "15")
	t.Setenv("JACKUI_DL_MAX_STALLS", "2")
	t.Setenv("JACKUI_DL_AGING_STEP_MIN", "30")
	t.Setenv("JACKUI_DL_AGING_CAP", "100")
	t.Setenv("JACKUI_DL_ROTATION", "true")

	cfg := &Config{}
	applyDownloadsQueueEnv(cfg)
	q := cfg.DownloadsQueue
	if q.MaxActive != 5 || q.StallThresholdMin != 15 || q.MaxStalls != 2 || q.AgingStepMin != 30 || q.AgingCap != 100 {
		t.Fatalf("env overrides not applied: %+v", q)
	}
	if q.MaxConcurrentVerify != 2 {
		t.Errorf("max_concurrent_verify env not applied: got %d", q.MaxConcurrentVerify)
	}
	if !q.RotationEnabled {
		t.Error("rotation should be enabled via env")
	}
}

func TestApplyDownloadsQueueEnv_AutoPromoteArr(t *testing.T) {
	for _, v := range []string{"1", "true", "TRUE"} {
		t.Run(v, func(t *testing.T) {
			t.Setenv("JACKUI_DL_AUTO_PROMOTE_ARR", v)
			cfg := &Config{}
			applyDownloadsQueueEnv(cfg)
			if !cfg.DownloadsQueue.AutoPromoteArr {
				t.Fatalf("auto-promote should be enabled by env %q", v)
			}
		})
	}
	// Unset / bogus values leave it off.
	t.Setenv("JACKUI_DL_AUTO_PROMOTE_ARR", "nope")
	cfg := &Config{}
	applyDownloadsQueueEnv(cfg)
	if cfg.DownloadsQueue.AutoPromoteArr {
		t.Error("auto-promote should stay off for a non-truthy value")
	}
}

func TestActiveEnvOverrides_ReportsQueueKeys(t *testing.T) {
	t.Setenv("JACKUI_DL_MAX_ACTIVE", "4")
	out := ActiveEnvOverrides()
	if out["JACKUI_DL_MAX_ACTIVE"] != "4" {
		t.Fatalf("expected queue env key reported, got %q", out["JACKUI_DL_MAX_ACTIVE"])
	}
}

// JACKUI_DL_MAX_STALLS=0 means "never pause, cycle forever" (the scheduler
// skips the pause when MaxStalls is 0); it must not be turned into the default.
func TestApplyDownloadsQueueEnv_MaxStallsZeroFromEnvMeansNeverPause(t *testing.T) {
	t.Setenv("JACKUI_DL_MAX_STALLS", "0")
	cfg := &Config{DownloadsQueue: DownloadsQueueConfig{MaxStalls: 5}}
	applyDownloadsQueueEnv(cfg)
	if got := cfg.DownloadsQueue.MaxStalls; got != 0 {
		t.Fatalf("JACKUI_DL_MAX_STALLS=0 must keep 0 (never pause), got %d", got)
	}
}

// A 0 coming from config.yaml stays "unset → 3": Save writes absent keys back as
// 0, so honouring it would silently switch existing installs to never-pause.
func TestApplyDownloadsQueueEnv_MaxStallsZeroFromFileDefaults(t *testing.T) {
	t.Setenv("JACKUI_DL_MAX_STALLS", "")
	cfg := &Config{}
	applyDownloadsQueueEnv(cfg)
	if got := cfg.DownloadsQueue.MaxStalls; got != 3 {
		t.Fatalf("file max_stalls 0 must default to 3, got %d", got)
	}
}

func TestApplyDownloadsQueueEnv_NegativeMaxStallsDefaults(t *testing.T) {
	t.Setenv("JACKUI_DL_MAX_STALLS", "-1")
	cfg := &Config{}
	applyDownloadsQueueEnv(cfg)
	takeEnvWarnings()
	if got := cfg.DownloadsQueue.MaxStalls; got != 3 {
		t.Fatalf("negative JACKUI_DL_MAX_STALLS must fall back to 3, got %d", got)
	}
	t.Setenv("JACKUI_DL_MAX_STALLS", "")
	cfg = &Config{DownloadsQueue: DownloadsQueueConfig{MaxStalls: -2}}
	applyDownloadsQueueEnv(cfg)
	if got := cfg.DownloadsQueue.MaxStalls; got != 3 {
		t.Fatalf("negative file max_stalls must fall back to 3, got %d", got)
	}
}
