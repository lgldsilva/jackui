package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/streamer"
)

type prefsFixture struct {
	cfg  *config.Config
	path string
	s    *streamer.Streamer
	r    *gin.Engine
}

func clearPrefEnv(t *testing.T) {
	t.Helper()
	for _, p := range preferences {
		if p.env != "" {
			t.Setenv(p.env, "")
		}
	}
}

func prefsRouter(cfg *config.Config, path string, s *streamer.Streamer) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	p := NewPreferences(cfg, path, s)
	r.GET("/preferences", p.Get)
	r.PATCH("/preferences", p.Patch)
	r.PUT("/stream", StreamUpdateSettings(cfg, path, s))
	r.PUT("/queue", DownloadsUpdateSettings(cfg, path, nil))
	return r
}

// newPrefsFixture loads the config from yaml, as the server does.
func newPrefsFixture(t *testing.T, yaml string) *prefsFixture {
	t.Helper()
	clearPrefEnv(t)
	return loadPrefsFixture(t, yaml)
}

func loadPrefsFixture(t *testing.T, yaml string) *prefsFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := streamer.NewForTesting()
	return &prefsFixture{cfg: cfg, path: path, s: s, r: prefsRouter(cfg, path, s)}
}

func (f *prefsFixture) do(method, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, req)
	return w
}

func (f *prefsFixture) ok(t *testing.T, method, target, body string) preferencesResponse {
	t.Helper()
	w := f.do(method, target, body)
	var resp preferencesResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%s %s %s = %d %s (%v)", method, target, body, w.Code, w.Body, err)
	}
	return resp
}

// The registry's defaults, stored types and ranges must match what Load
// produces for a config file that says nothing.
func TestPreferences_DefaultsMatchAnEmptyConfig(t *testing.T) {
	f := newPrefsFixture(t, "port: 8989\n")
	resp := f.ok(t, "GET", "/preferences", "")
	if len(resp.Preferences) != len(preferences) || resp.RestartPending {
		t.Fatalf("got %d keys (pending %v), want %d", len(resp.Preferences), resp.RestartPending, len(preferences))
	}
	camel := regexp.MustCompile(`^[a-z]+([A-Z][a-z]*)*$`)
	secret := regexp.MustCompile(`(?i)password|passkey|secret|token|apikey`)
	for i := range preferences {
		p := &preferences[i]
		v := resp.Preferences[p.key]
		if !camel.MatchString(p.key) || secret.MatchString(p.key) {
			t.Errorf("bad key name %q", p.key)
		}
		if !reflect.DeepEqual(v.InForce, v.Default) || v.EnvManaged != "" || v.RestartPending || v.Group == "" {
			t.Errorf("%s = %+v, want the default in force", p.key, v)
		}
	}
}

// Every key round-trips on its own: it changes, persists and leaves the rest.
func TestPreferences_PatchChangesOnlyTheKeysSent(t *testing.T) {
	want := map[string]string{
		"maxDownloadRate": "307201", "maxUploadRate": "2048", "maxConnsPerTorrent": "80", "halfOpenConns": "31",
		"peersHighWater": "601", "seedTrackers": `["a.example","b"]`, "maxActive": "7", "perUserMaxActive": "2",
		"maxConcurrentVerify": "4", "stallThresholdMin": "11", "maxStalls": "5", "agingStepMin": "12", "agingCap": "13",
		"rotationEnabled": "true", "autoPromoteArr": "true", "transferConcurrencyMode": `"serial"`, "readaheadMB": "48",
		"storageBackend": `"mmap"`, "pieceHashers": "6", "maxCacheGB": "9", "hlsMediaRenditions": "true",
		"cacheTTLDays": "30", "cacheTTLFavorites": "true",
	}
	if len(want) != len(preferences) {
		t.Fatalf("%d keys covered, registry has %d", len(want), len(preferences))
	}
	f := newPrefsFixture(t, "port: 8989\n")
	sent := map[string]bool{}
	for _, p := range preferences {
		resp := f.ok(t, "PATCH", "/preferences", fmt.Sprintf(`{%q:%s}`, p.key, want[p.key]))
		sent[p.key] = true
		// A second node loading the file sees exactly what was sent so far.
		disk := prefsRouter(mustLoad(t, f.path), f.path, nil)
		w := httptest.NewRecorder()
		disk.ServeHTTP(w, httptest.NewRequest("GET", "/preferences", nil))
		var reloaded preferencesResponse
		if err := json.Unmarshal(w.Body.Bytes(), &reloaded); err != nil {
			t.Fatal(err)
		}
		for _, k := range preferences {
			got, _ := json.Marshal(resp.Preferences[k.key].Saved)
			onDisk, _ := json.Marshal(reloaded.Preferences[k.key].Saved)
			if string(got) != string(onDisk) || (string(got) == want[k.key]) != sent[k.key] {
				t.Errorf("after %s: %s = %s, on disk %s", p.key, k.key, got, onDisk)
			}
		}
	}
	if down, up := f.s.RateLimits(); down != 307201 || up != 2048 {
		t.Errorf("live rates = %d/%d", down, up)
	}
	if f.s.StreamReadaheadForTesting() != 48<<20 {
		t.Errorf("live readahead = %d", f.s.StreamReadaheadForTesting())
	}
	if n := f.s.VerifyConcurrency(); n != 4 {
		t.Errorf("live verify concurrency = %d", n)
	}
	if resp := f.ok(t, "PATCH", "/preferences", `{"seedTrackers":[" x ",""],"rotationEnabled":false,"maxDownloadRate":0}`); !reflect.DeepEqual(resp.Preferences["seedTrackers"].Saved, []any{"x"}) ||
		resp.Preferences["rotationEnabled"].Saved != false || resp.Preferences["maxDownloadRate"].InForce != 0.0 {
		t.Errorf("zero values not applied: %+v", resp.Preferences)
	}
}

func mustLoad(t *testing.T, path string) *config.Config {
	t.Helper()
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestPreferences_InvalidKeyRefusesTheWholeRequest(t *testing.T) {
	f := newPrefsFixture(t, "port: 8989\n")
	before, _ := os.ReadFile(f.path)
	want := settingsSnapshot(f.cfg)
	bad := map[string][]string{
		"maxActive":               {`0`, `-1`, `2147483648`, `1.5`, `"3"`, `null`, ` null `, `true`, `[1]`, `99999999999999999999`},
		"maxDownloadRate":         {`-1`, `1099511627777`, `null`},
		"agingCap":                {`0`},
		"rotationEnabled":         {`1`, `"true"`, `null`},
		"storageBackend":          {`"hunter2"`, `""`, `1`, `null`},
		"transferConcurrencyMode": {`"Serial"`},
		"seedTrackers":            {`"hunter2"`, `[1]`, `["a",null]`, `null`},
		"noSuchKey":               {`1`, `null`},
		"jackettApiKey":           {`"hunter2"`},
	}
	for key, values := range bad {
		for _, v := range values {
			w := f.do("PATCH", "/preferences", fmt.Sprintf(`{"maxStalls":9,"readaheadMB":9,"%s":%s}`, key, v))
			var e struct{ Error, Key string }
			if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || w.Code != http.StatusBadRequest || e.Key != key || !strings.HasPrefix(e.Error, key) {
				t.Errorf("%s=%s: %d %s", key, v, w.Code, w.Body)
			}
			if strings.Contains(w.Body.String(), "hunter2") {
				t.Errorf("%s: the value is echoed: %s", key, w.Body)
			}
		}
	}
	for _, body := range []string{``, `null`, `[]`, `1`, `{"maxActive":4`, `{"maxActive":4} x`} {
		if w := f.do("PATCH", "/preferences", body); w.Code != http.StatusBadRequest {
			t.Errorf("body %q: status = %d", body, w.Code)
		}
	}
	after, _ := os.ReadFile(f.path)
	if !reflect.DeepEqual(settingsSnapshot(f.cfg), want) || string(after) != string(before) {
		t.Error("a refused request changed the settings")
	}
	if w := f.do("PATCH", "/preferences", fmt.Sprintf(`{%q:1}`, strings.Repeat("k", 500))); len(w.Body.String()) > 250 {
		t.Errorf("a long unknown key is echoed whole: %d bytes", w.Body.Len())
	}
}

// Pending is judged against the values the process booted with.
func TestPreferences_RestartPending(t *testing.T) {
	f := newPrefsFixture(t, "stream:\n  max_conns_per_torrent: 40\n")
	if resp := f.ok(t, "PATCH", "/preferences", `{"readaheadMB":8}`); resp.RestartPending {
		t.Error("a live key must not ask for a restart")
	}
	resp := f.ok(t, "PATCH", "/preferences", `{"maxConnsPerTorrent":80}`)
	v := resp.Preferences["maxConnsPerTorrent"]
	if !resp.RestartPending || !v.RestartPending || v.Saved != 80.0 || v.InForce != 40.0 {
		t.Errorf("after the change: %+v", v)
	}
	// An unrelated or repeated request does not make it go away.
	for _, body := range []string{`{}`, `{"maxActive":5}`, `{"maxConnsPerTorrent":80}`} {
		if !f.ok(t, "PATCH", "/preferences", body).RestartPending {
			t.Errorf("%s cleared the pending restart", body)
		}
	}
	if w := f.do("PUT", "/stream", `{"readaheadMB":9}`); !strings.Contains(w.Body.String(), `"restartRequired":true`) {
		t.Errorf("PUT lost the pending restart: %s", w.Body)
	}
	if f.ok(t, "PATCH", "/preferences", `{"maxConnsPerTorrent":40}`).RestartPending {
		t.Error("undoing the change must clear the pending restart")
	}
}

func TestPreferences_FailedSaveChangesNothing(t *testing.T) {
	f := newPrefsFixture(t, "stream:\n  seed_trackers: [a]\n  max_download_rate: 100\n")
	f.s.SetRateLimits(100, 0)
	want := settingsSnapshot(f.cfg)
	r := prefsRouter(f.cfg, filepath.Join(t.TempDir(), "missing", "config.yaml"), f.s)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("PATCH", "/preferences",
		strings.NewReader(`{"maxDownloadRate":5,"seedTrackers":["b"],"transferConcurrencyMode":"serial","rotationEnabled":true,"maxActive":9}`)))
	if w.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", w.Code)
	}
	if got := settingsSnapshot(f.cfg); !reflect.DeepEqual(got, want) {
		t.Errorf("in memory %+v, want %+v", got, want)
	}
	if down, _ := f.s.RateLimits(); down != 100 {
		t.Errorf("an unsaved limit went live: %d", down)
	}
}

func TestPreferences_EnvManagedAndScheduledValues(t *testing.T) {
	clearPrefEnv(t)
	t.Setenv("JACKUI_DL_MAX_STALLS", "0")
	t.Setenv("JACKUI_STREAM_DOWN_MBPS", "1")
	t.Setenv("JACKUI_MAX_CONNS", "invalid")
	t.Setenv("JACKUI_DL_ROTATION", "TRUE")
	t.Setenv("JACKUI_HLS_MEDIA_RENDITIONS", "TRUE") // ignored by Load
	f := loadPrefsFixture(t, "stream:\n  bandwidth_schedules: [{time_range: \"00:00-23:59\", max_download_rate: 7, max_upload_rate: 8}]\n")
	got := f.ok(t, "GET", "/preferences", "").Preferences
	for key, env := range map[string]string{
		"maxStalls": "JACKUI_DL_MAX_STALLS", "maxDownloadRate": "JACKUI_STREAM_DOWN_MBPS",
		"rotationEnabled": "JACKUI_DL_ROTATION", "maxConnsPerTorrent": "", "hlsMediaRenditions": "", "storageBackend": "",
	} {
		if got[key].EnvManaged != env {
			t.Errorf("%s: envManaged = %q, want %q", key, got[key].EnvManaged, env)
		}
	}
	if v := got["maxDownloadRate"]; v.Saved != 1048576.0 || v.InForce != 7.0 {
		t.Errorf("inside a window: %+v", v)
	}
	if v := got["maxUploadRate"]; v.InForce != 8.0 {
		t.Errorf("inside a window: %+v", v)
	}
	// 0 can only come from the env; echoing it back must not block the rest.
	if v := f.ok(t, "PATCH", "/preferences", `{"maxStalls":0,"maxActive":4}`).Preferences["maxStalls"]; v.Saved != 0.0 {
		t.Errorf("maxStalls = %+v", v)
	}
}

func TestPreferences_EdgeRefusesKeysThePrimaryOwns(t *testing.T) {
	f := newPrefsFixture(t, "port: 8989\n")
	f.cfg.Node.Role = config.NodeRoleEdge
	got := f.ok(t, "GET", "/preferences", "").Preferences
	for _, p := range preferences {
		if _, listed := got[p.key]; listed == p.primaryOnly {
			t.Errorf("%s: listed on the edge = %v", p.key, listed)
		}
	}
	for _, key := range []string{"maxActive", "seedTrackers"} {
		if w := f.do("PATCH", "/preferences", fmt.Sprintf(`{"readaheadMB":9,%q:1}`, key)); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), key+": can only") {
			t.Errorf("%s: %d %s", key, w.Code, w.Body)
		}
	}
	if v := f.ok(t, "PATCH", "/preferences", `{"readaheadMB":9}`).Preferences["readaheadMB"]; v.InForce != 9.0 {
		t.Errorf("readaheadMB = %+v", v)
	}
	if w := f.do("PUT", "/stream", `{"seedTrackers":["t"]}`); w.Code != http.StatusOK {
		t.Errorf("PUT on the edge = %d %s", w.Code, w.Body)
	}
}

// Run under -race. Writers of different keys must not undo each other, whichever
// endpoint they use.
func TestPreferences_ConcurrentWritersAllSurvive(t *testing.T) {
	f := newPrefsFixture(t, "port: 8989\n")
	f.r.PUT("/config", UpdateConfig(f.cfg, f.path, nil, nil))
	f.r.POST("/limits", StreamSetLimits(f.cfg, f.path, f.s))
	const rounds = 8
	writers := []struct{ method, target, format string }{
		{"PATCH", "/preferences", `{"maxActive":%d}`},
		{"PATCH", "/preferences", `{"maxStalls":%d}`},
		{"PATCH", "/preferences", `{"readaheadMB":%d}`},
		{"PUT", "/stream", `{"pieceHashers":%d}`},
		{"PUT", "/queue", `{"agingCap":%d}`},
		{"PUT", "/config", `{"port":%d}`},
		{"POST", "/limits", `{"up":%d}`},
	}
	var wg sync.WaitGroup
	for _, wr := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 1; i <= rounds; i++ {
				if w := f.do(wr.method, wr.target, fmt.Sprintf(wr.format, i)); w.Code != http.StatusOK {
					t.Errorf("%s %s = %d %s", wr.method, wr.target, w.Code, w.Body)
				}
				f.do("GET", "/preferences", "")
			}
		}()
	}
	wg.Wait()
	for name, cfg := range map[string]*config.Config{"memory": f.cfg, "disk": mustLoad(t, f.path)} {
		q, st := cfg.DownloadsQueueSnapshot(), cfg.StreamSnapshot()
		got := []int{q.MaxActive, q.MaxStalls, st.ReadaheadMB, st.PieceHashers, q.AgingCap, cfg.PortSnapshot(), int(st.MaxUploadRate)}
		for i, v := range got {
			if v != rounds {
				t.Errorf("%s: %s %s lost its update: %d", name, writers[i].method, writers[i].format, v)
			}
		}
	}
}

// Out-of-range values in a hand-edited file must not block a partial PUT.
func TestStreamUpdateSettings_HandEditedValuesDoNotBlockOthers(t *testing.T) {
	f := newPrefsFixture(t, "stream:\n  peers_high_water: -4\n  max_upload_rate: -1\n")
	if w := f.do("PUT", "/stream", `{"readaheadMB":5}`); w.Code != http.StatusOK {
		t.Errorf("status = %d: %s", w.Code, w.Body)
	}
}

type brokenBody struct{}

func (brokenBody) Read([]byte) (int, error) { return 0, fmt.Errorf("connection reset") }

func TestSettingsWriters_UnreadableBodyIsRefused(t *testing.T) {
	f := newPrefsFixture(t, "port: 8989\n")
	for target, method := range map[string]string{"/preferences": "PATCH", "/stream": "PUT", "/queue": "PUT"} {
		w := httptest.NewRecorder()
		f.r.ServeHTTP(w, httptest.NewRequest(method, target, brokenBody{}))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d", target, w.Code)
		}
	}
	if w := f.do("PUT", "/queue", `nope`); w.Code != http.StatusBadRequest {
		t.Errorf("status = %d", w.Code)
	}
}
