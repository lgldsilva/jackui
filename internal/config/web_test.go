package config

import (
	"slices"
	"testing"
)

func TestWebEnv(t *testing.T) {
	cfg := &Config{}
	applyWebEnv(cfg)
	if w := cfg.Web; w.OriginCheckOff || len(w.AllowedOrigins)+len(w.AllowedHosts)+len(w.FrameAncestors) != 0 {
		t.Fatalf("defaults = %+v, want the check on and empty lists", w)
	}

	t.Setenv("JACKUI_ALLOWED_ORIGINS", " https://a.test, app://b ,,")
	t.Setenv("JACKUI_ALLOWED_HOSTS", "a.test,nas.lan")
	t.Setenv("JACKUI_FRAME_ANCESTORS", "https://dash.test")
	applyEnvOverrides(cfg)
	if !slices.Equal(cfg.Web.AllowedOrigins, []string{"https://a.test", "app://b"}) ||
		!slices.Equal(cfg.Web.AllowedHosts, []string{"a.test", "nas.lan"}) ||
		!slices.Equal(cfg.Web.FrameAncestors, []string{"https://dash.test"}) {
		t.Fatalf("lists = %+v", cfg.Web)
	}
	if ActiveEnvOverrides()["JACKUI_ALLOWED_HOSTS"] == "" {
		t.Error("JACKUI_ALLOWED_HOSTS missing from ActiveEnvOverrides")
	}

	// A typo must not switch the protection off.
	for v, off := range map[string]bool{"off": true, "0": true, "FALSE": true, "no": true, "on": false, "1": false, "oof": false} {
		t.Setenv("JACKUI_ORIGIN_CHECK", v)
		applyWebEnv(cfg)
		if cfg.Web.OriginCheckOff != off {
			t.Errorf("JACKUI_ORIGIN_CHECK=%s: off = %v, want %v", v, cfg.Web.OriginCheckOff, off)
		}
	}
}
