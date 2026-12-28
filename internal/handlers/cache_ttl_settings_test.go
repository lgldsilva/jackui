package handlers

import (
	"net/http"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/streamer"
)

func TestStreamSettings_CacheTTL(t *testing.T) {
	cfg, path := newTestConfig(t)
	s := streamer.NewForTesting()
	if w := putSettings(t, cfg, path, s, `{"cacheTTLDays":30,"cacheTTLFavorites":true}`); w.Code != http.StatusOK {
		t.Fatalf("PUT = %d %s", w.Code, w.Body)
	}
	saved, err := config.Load(path)
	if err != nil || saved.Stream.CacheTTLDays != 30 || !saved.Stream.CacheTTLFavorites {
		t.Fatalf("saved %+v, %v", saved.Stream, err)
	}
	st := cfg.StreamSnapshot()
	if got := streamSettingsOf(&st); got.CacheTTLDays != 30 || !got.CacheTTLFavorites {
		t.Errorf("GET would answer %+v", got)
	}
	for _, body := range []string{`{"cacheTTLDays":-1}`, `{"cacheTTLDays":3651}`} {
		if w := putSettings(t, cfg, path, s, body); w.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", body, w.Code)
		}
	}
	// A hand-edited value out of range must not refuse unrelated saves.
	cfg.Update(func(c *config.Config) { c.Stream.CacheTTLDays = 99999 })
	if w := putSettings(t, cfg, path, s, `{"readaheadMB":8}`); w.Code != http.StatusOK || cfg.Stream.CacheTTLDays != streamer.MaxCacheTTLDays {
		t.Errorf("PUT = %d, days = %d", w.Code, cfg.Stream.CacheTTLDays)
	}
}
