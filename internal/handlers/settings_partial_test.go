package handlers

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// fullSettingsConfig has a non-zero value in every setting the PUT endpoints write.
func fullSettingsConfig(t *testing.T) (*config.Config, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	cfg := queueConfigForTest()
	cfg.Port = 9000
	cfg.Jackett.URL, cfg.Jackett.APIKey = "http://jackett:9117", "key"
	cfg.DownloadClients = []config.DownloadClient{{ID: "a", Name: "A", Password: "pw"}}
	st := &cfg.Stream
	st.MaxDownloadRate, st.MaxUploadRate = 1000, 200
	st.ReadaheadMB, st.StorageBackend = 48, config.StorageBackendMmap
	st.MaxConnsPerTorrent, st.HalfOpenConns, st.PeersHighWater, st.PieceHashers = 80, 30, 600, 4
	st.MaxCacheGB, st.SeedTrackers, st.HLSMediaRenditions = 100, []string{"one", "two"}, true
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	return cfg, path
}

func sendJSON(h gin.HandlerFunc, method, body string) *httptest.ResponseRecorder {
	r := gin.New()
	r.Handle(method, "/x", h)
	req := httptest.NewRequest(method, "/x", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// Regression: an older or partial client wiped every setting it did not send.
func TestSettingsPUT_OmittedFieldsKeepTheirValue(t *testing.T) {
	cases := map[string]struct {
		handler func(*config.Config, string) gin.HandlerFunc
		body    string
		change  func(*config.Config)
	}{
		"stream": {
			func(c *config.Config, p string) gin.HandlerFunc { return StreamUpdateSettings(c, p, nil) },
			`{"readaheadMB":16}`, func(c *config.Config) { c.Stream.ReadaheadMB = 16 },
		},
		"downloads": {
			func(c *config.Config, p string) gin.HandlerFunc { return DownloadsUpdateSettings(c, p, nil) },
			`{"maxActive":7}`, func(c *config.Config) { c.DownloadsQueue.MaxActive = 7 },
		},
		// The bodies the old validators let through, so the wipe was silent.
		"stream with a valid backend": {
			func(c *config.Config, p string) gin.HandlerFunc { return StreamUpdateSettings(c, p, nil) },
			`{"storageBackend":"mmap","readaheadMB":16}`, func(c *config.Config) { c.Stream.ReadaheadMB = 16 },
		},
		"downloads with the required numbers": {
			func(c *config.Config, p string) gin.HandlerFunc { return DownloadsUpdateSettings(c, p, nil) },
			`{"maxActive":7,"stallThresholdMin":5,"maxStalls":3}`, func(c *config.Config) { c.DownloadsQueue.MaxActive = 7 },
		},
		"config port": {
			func(c *config.Config, p string) gin.HandlerFunc { return UpdateConfig(c, p, nil, nil) },
			`{"port":9001}`, func(c *config.Config) { c.Port = 9001 },
		},
		"config jackett key": {
			func(c *config.Config, p string) gin.HandlerFunc { return UpdateConfig(c, p, nil, nil) },
			`{"jackett":{"apiKey":"new"}}`, func(c *config.Config) { c.Jackett.APIKey = "new" },
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cfg, path := fullSettingsConfig(t)
			want, _ := fullSettingsConfig(t)
			tc.change(want)
			if w := sendJSON(tc.handler(cfg, path), http.MethodPut, tc.body); w.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", w.Code, w.Body)
			}
			if !reflect.DeepEqual(cfg, want) {
				t.Errorf("partial PUT changed other settings:\n got %+v\nwant %+v", cfg, want)
			}
		})
	}
}

func TestSettingsPUT_ExplicitZeroValuesApply(t *testing.T) {
	cfg, path := fullSettingsConfig(t)
	live := cfg.StreamSnapshot().SeedTrackers
	w := sendJSON(StreamUpdateSettings(cfg, path, streamer.NewForTesting()), http.MethodPut,
		`{"maxDownloadRate":0,"readaheadMB":0,"maxConnsPerTorrent":0,"seedTrackers":[],"hlsMediaRenditions":false}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	st := cfg.StreamSnapshot()
	if st.MaxDownloadRate != 0 || st.ReadaheadMB != 0 || st.MaxConnsPerTorrent != 0 || len(st.SeedTrackers) != 0 || st.HLSMediaRenditions {
		t.Errorf("explicit zero ignored: %+v", st)
	}

	// Decoding must not write into the slice earlier snapshots still hold.
	sendJSON(StreamUpdateSettings(cfg, path, nil), http.MethodPut, `{"seedTrackers":["x"]}`)
	if live[0] != "one" {
		t.Errorf("a snapshot's slice was mutated: %v", live)
	}

	w = sendJSON(DownloadsUpdateSettings(cfg, path, nil), http.MethodPut,
		`{"perUserMaxActive":0,"rotationEnabled":false,"autoPromoteArr":false,"maxConcurrentVerify":0}`)
	q := cfg.DownloadsQueueSnapshot()
	if w.Code != http.StatusOK || q.PerUserMaxActive != 0 || q.RotationEnabled || q.AutoPromoteArr || q.MaxConcurrentVerify != 1 {
		t.Errorf("status = %d, queue = %+v", w.Code, q)
	}

	w = sendJSON(UpdateConfig(cfg, path, nil, nil), http.MethodPut, `{"jackett":{"url":""},"downloadClients":[]}`)
	if w.Code != http.StatusOK || cfg.Jackett.URL != "" || cfg.Jackett.APIKey != "key" || len(cfg.DownloadClients) != 0 {
		t.Errorf("status = %d, config = %+v", w.Code, cfg)
	}
}

// A refused save must leave memory (and the streamer) as the file has it.
func TestSettingsPUT_FailedSaveRollsBack(t *testing.T) {
	cfg, _ := fullSettingsConfig(t)
	want, _ := fullSettingsConfig(t)
	bad := filepath.Join(t.TempDir(), "missing", "config.yaml")
	applied := false
	for name, h := range map[string]struct {
		handler gin.HandlerFunc
		body    string
	}{
		"downloads": {DownloadsUpdateSettings(cfg, bad, func(int) { applied = true }), `{"maxActive":9,"transferConcurrencyMode":"auto","maxConcurrentVerify":5}`},
		"config":    {UpdateConfig(cfg, bad, nil, nil), `{"port":1,"jackett":{"url":"u","apiKey":"k"},"downloadClients":[]}`},
		"stream":    {StreamUpdateSettings(cfg, bad, nil), `{"maxCacheGB":1,"seedTrackers":["z"]}`},
	} {
		if w := sendJSON(h.handler, http.MethodPut, h.body); w.Code != http.StatusInternalServerError {
			t.Errorf("%s: status = %d, want 500", name, w.Code)
		}
	}
	if applied || !reflect.DeepEqual(cfg, want) {
		t.Errorf("applied=%v\n got %+v\nwant %+v", applied, cfg, want)
	}
}
