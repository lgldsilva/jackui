package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/streamer"
)

type limitsFixture struct {
	cfg  *config.Config
	path string
	s    *streamer.Streamer
	r    *gin.Engine
}

func newLimitsFixture(t *testing.T) *limitsFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	cfg, path := newTestConfig(t)
	f := &limitsFixture{cfg: cfg, path: path, s: streamer.NewForTesting(), r: gin.New()}
	f.r.GET("/limits", StreamGetLimits(cfg))
	f.r.POST("/limits", StreamSetLimits(cfg, path, f.s))
	f.r.GET("/settings", StreamGetSettings(cfg))
	f.r.PUT("/settings", StreamUpdateSettings(cfg, path, f.s))
	return f
}

// openWindow makes an all-day schedule active, as if the scheduler had ticked.
func (f *limitsFixture) openWindow(down, up int64) {
	f.cfg.Update(func(c *config.Config) {
		c.Stream.BandwidthSchedules = []config.BandwidthSchedule{{TimeRange: "00:00-23:59", MaxDownloadRate: down, MaxUploadRate: up}}
	})
	f.s.SetRateLimits(down, up)
}

func (f *limitsFixture) call(method, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, req)
	return w
}

func (f *limitsFixture) wantLimits(t *testing.T, want rateLimitsView) {
	t.Helper()
	var got rateLimitsView
	if err := json.Unmarshal(f.call("GET", "/limits", "").Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Down != want.Down || got.Up != want.Up || got.EffectiveDown != want.EffectiveDown ||
		got.EffectiveUp != want.EffectiveUp || got.Window != want.Window {
		t.Errorf("limits = %+v, want %+v", got, want)
	}
	if down, up := f.s.RateLimits(); down != want.EffectiveDown || up != want.EffectiveUp {
		t.Errorf("live = %d/%d, want %d/%d", down, up, want.EffectiveDown, want.EffectiveUp)
	}
	onDisk, err := config.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if onDisk.Stream.MaxDownloadRate != want.Down || onDisk.Stream.MaxUploadRate != want.Up {
		t.Errorf("on disk = %d/%d, want %d/%d", onDisk.Stream.MaxDownloadRate, onDisk.Stream.MaxUploadRate, want.Down, want.Up)
	}
}

// Regression: limits set on the Downloads screen vanished on restart.
func TestStreamSetLimits_PersistsAndKeepsOmittedDirection(t *testing.T) {
	f := newLimitsFixture(t)
	if w := f.call("POST", "/limits", `{"down":307201,"up":2048}`); w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	f.wantLimits(t, rateLimitsView{Down: 307201, Up: 2048, EffectiveDown: 307201, EffectiveUp: 2048})

	f.call("POST", "/limits", `{"down":0}`)
	f.wantLimits(t, rateLimitsView{Up: 2048, EffectiveUp: 2048})
	f.call("POST", "/limits", `{"up":4096}`)
	f.wantLimits(t, rateLimitsView{Up: 4096, EffectiveUp: 4096})
	if w := f.call("POST", "/limits", `{}`); w.Code != http.StatusOK {
		t.Errorf("empty change: status = %d", w.Code)
	}
	f.wantLimits(t, rateLimitsView{Up: 4096, EffectiveUp: 4096})
}

func TestStreamSetLimits_InsideWindowChangesOnlyTheBase(t *testing.T) {
	f := newLimitsFixture(t)
	f.openWindow(50, 10)
	w := f.call("POST", "/limits", `{"down":9000}`)
	var resp rateLimitsView
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.Window != "00:00-23:59" || resp.Down != 9000 {
		t.Errorf("response = %s (%v)", w.Body, err)
	}
	f.wantLimits(t, rateLimitsView{Down: 9000, EffectiveDown: 50, EffectiveUp: 10, Window: "00:00-23:59"})
}

// Regression: GET served the live (window) limit, so saving the form it filled
// persisted that limit as the base.
func TestStreamSettings_RoundTripInsideWindowKeepsTheBase(t *testing.T) {
	f := newLimitsFixture(t)
	f.call("POST", "/limits", `{"down":1000000,"up":300}`)
	f.openWindow(50, 10)
	form := f.call("GET", "/settings", "").Body.String()
	w := f.call("PUT", "/settings", form)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"window":"00:00-23:59"`) {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	f.wantLimits(t, rateLimitsView{Down: 1000000, Up: 300, EffectiveDown: 50, EffectiveUp: 10, Window: "00:00-23:59"})
}

func TestStreamRateLimits_RejectsOutOfRange(t *testing.T) {
	f := newLimitsFixture(t)
	for _, body := range []string{`{"down":-1}`, `{"up":-1}`, `{"down":1099511627777}`, `{"up":9223372036854775807}`, `{"down":1.5}`} {
		if w := f.call("POST", "/limits", body); w.Code != http.StatusBadRequest {
			t.Errorf("POST %s: status = %d, want 400", body, w.Code)
		}
	}
	if w := f.call("PUT", "/settings", `{"storageBackend":"file","maxUploadRate":1099511627777}`); w.Code != http.StatusBadRequest {
		t.Errorf("PUT over the cap: status = %d, want 400", w.Code)
	}
	f.wantLimits(t, rateLimitsView{})
}

// A save that never reached the disk must not claim success, reach the live
// limiters or stay in memory for the scheduler and the next save to pick up.
func TestStreamRateLimits_FailedSaveChangesNothing(t *testing.T) {
	f := newLimitsFixture(t)
	f.call("POST", "/limits", `{"down":1000,"up":200}`)
	before := f.cfg.StreamSnapshot()
	f.r.POST("/broken", StreamSetLimits(f.cfg, filepath.Join(t.TempDir(), "missing", "config.yaml"), f.s))
	f.r.PUT("/broken", StreamUpdateSettings(f.cfg, filepath.Join(t.TempDir(), "missing", "config.yaml"), f.s))

	for method, body := range map[string]string{
		"POST": `{"down":5}`, "PUT": `{"storageBackend":"mmap","maxDownloadRate":5,"readaheadMB":9}`,
	} {
		if w := f.call(method, "/broken", body); w.Code != http.StatusInternalServerError {
			t.Errorf("%s: status = %d, want 500", method, w.Code)
		}
	}
	after := f.cfg.StreamSnapshot()
	if after.StorageBackend != before.StorageBackend || after.ReadaheadMB != before.ReadaheadMB {
		t.Errorf("failed PUT stayed in memory: %+v", after)
	}
	f.wantLimits(t, rateLimitsView{Down: 1000, Up: 200, EffectiveDown: 1000, EffectiveUp: 200})
}

func TestStreamGetLimits_ReportsEnvManagedDirections(t *testing.T) {
	f := newLimitsFixture(t)
	t.Setenv("JACKUI_STREAM_DOWN_MBPS", "1")
	t.Setenv("JACKUI_STREAM_UP_MBPS", "2")
	if body := f.call("GET", "/limits", "").Body.String(); !strings.Contains(body, `"envManaged":["down","up"]`) {
		t.Errorf("body = %s", body)
	}
}

// Run under -race. Concurrent one-direction saves must not undo each other.
func TestRateLimitSaver_ConcurrentDirections(t *testing.T) {
	f := newLimitsFixture(t)
	save := RateLimitSaver(f.cfg, f.path, f.s)
	var wg sync.WaitGroup
	for i := int64(1); i <= 5; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := save(&i, nil); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			f.call("POST", "/limits", `{"up":77}`)
		}()
	}
	wg.Wait()
	five := int64(5)
	if err := save(&five, nil); err != nil {
		t.Fatal(err)
	}
	f.wantLimits(t, rateLimitsView{Down: 5, Up: 77, EffectiveDown: 5, EffectiveUp: 77})
}

func TestRateLimitBase_IgnoresTheActiveWindow(t *testing.T) {
	f := newLimitsFixture(t)
	down, up := int64(5000), int64(6000)
	if err := RateLimitSaver(f.cfg, f.path, f.s)(&down, &up); err != nil {
		t.Fatal(err)
	}
	f.openWindow(11, 22)
	if d, u := RateLimitBase(f.cfg)(); d != down || u != up {
		t.Errorf("base = %d/%d, want %d/%d", d, u, down, up)
	}
}
