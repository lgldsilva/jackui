package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

func newDownloadsStore(t *testing.T) *downloads.Store {
	t.Helper()
	s, err := downloads.New(seededPool(t))
	if err != nil {
		t.Fatal(err)
	}

	return s
}

func TestDownloadsList_Empty(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)

	router := gin.New()
	router.GET("/api/downloads", DownloadsList(store, nil, nil, nil, "", nil))

	req := httptest.NewRequest("GET", "/api/downloads", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", w.Code)
	}
	var list []interface{}
	json.Unmarshal(w.Body.Bytes(), &list)
	if list == nil {
		t.Error("expected non-nil empty array")
	}
}

func TestDownloadsCreate_Minimal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)

	router := gin.New()
	router.POST("/api/downloads", DownloadsCreate(store, nil))

	body := map[string]interface{}{
		"infoHash": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"magnet":   "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"name":     "Test Torrent",
	}
	b, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/api/downloads", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200; body: %s", w.Code, w.Body.String())
	}
}

func TestDownloadsCreate_MissingFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)

	router := gin.New()
	router.POST("/api/downloads", DownloadsCreate(store, nil))

	body := map[string]string{
		"name": "test",
	}
	b, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/api/downloads", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
}

func TestDownloadsDelete_InvalidID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)

	router := gin.New()
	router.DELETE("/api/downloads/:id", DownloadsDelete(store, nil))

	req := httptest.NewRequest("DELETE", "/api/downloads/notanumber", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
}

func TestDownloadsDelete_NotFound(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)

	router := gin.New()
	router.DELETE("/api/downloads/:id", DownloadsDelete(store, nil))

	req := httptest.NewRequest("DELETE", "/api/downloads/999", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	// Deleting a non-existent row is now IDEMPOTENT: 204, not 500. The old 500
	// was the silently-swallowed failure that left the row to reappear on the
	// next poll ("clicked Remove, nothing happened").
	if w.Code != http.StatusNoContent {
		t.Errorf("status = %d, want 204; body: %s", w.Code, w.Body.String())
	}
}

func TestDownloadsPause_InvalidID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)

	router := gin.New()
	router.PATCH("/api/downloads/:id/pause", DownloadsPause(store))

	req := httptest.NewRequest("PATCH", "/api/downloads/notanumber/pause", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
}

func TestDownloadsResume_InvalidID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)

	router := gin.New()
	router.PATCH("/api/downloads/:id/resume", DownloadsResume(store))

	req := httptest.NewRequest("PATCH", "/api/downloads/notanumber/resume", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
}

func TestDownloadsListFiltered_Empty(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)

	router := gin.New()
	router.GET("/api/downloads/filtered", DownloadsListFiltered(store, nil, nil, nil))

	req := httptest.NewRequest("GET", "/api/downloads/filtered?status=downloading", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", w.Code)
	}
}

func TestDownloadsTrackers_Empty(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)

	router := gin.New()
	router.GET("/api/downloads/trackers", DownloadsTrackers(store))

	req := httptest.NewRequest("GET", "/api/downloads/trackers", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", w.Code)
	}
}

func TestDownloadsCategories_Empty(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)

	router := gin.New()
	router.GET("/api/downloads/categories", DownloadsCategories(store))

	req := httptest.NewRequest("GET", "/api/downloads/categories", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", w.Code)
	}
}

func TestDownloadsPauseAll_Empty(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)

	router := gin.New()
	router.PATCH("/api/downloads/pause-all", DownloadsPauseAll(store))

	req := httptest.NewRequest("PATCH", "/api/downloads/pause-all", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", w.Code)
	}
	var resp map[string]int
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["affected"] != 0 {
		t.Errorf("affected = %d, want 0", resp["affected"])
	}
}

func TestDownloadsResumeAll_Empty(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)

	router := gin.New()
	router.PATCH("/api/downloads/resume-all", DownloadsResumeAll(store))

	req := httptest.NewRequest("PATCH", "/api/downloads/resume-all", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", w.Code)
	}
}

func TestDownloadsBatchPause_InvalidBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)

	router := gin.New()
	router.PATCH("/api/downloads/batch/pause", DownloadsBatchPause(store))

	req := httptest.NewRequest("PATCH", "/api/downloads/batch/pause", bytes.NewReader([]byte(`not json`)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
}

func TestDownloadsBatchResume_InvalidBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)

	router := gin.New()
	router.PATCH("/api/downloads/batch/resume", DownloadsBatchResume(store))

	req := httptest.NewRequest("PATCH", "/api/downloads/batch/resume", bytes.NewReader([]byte(`not json`)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
}

func TestDownloadsBatchDelete_EmptyIDs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)

	router := gin.New()
	router.POST("/api/downloads/batch/delete", DownloadsBatchDelete(store, nil, nil))

	body := map[string][]int{"ids": {}}
	b, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/api/downloads/batch/delete", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", w.Code)
	}
}

func TestDownloadsRecheck_InvalidID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)
	s := streamer.NewForTesting()

	router := gin.New()
	router.POST("/api/downloads/:id/recheck", DownloadsRecheck(store, s))

	req := httptest.NewRequest("POST", "/api/downloads/notanumber/recheck", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
}

func TestDownloadsDetails_InvalidID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)
	s := streamer.NewForTesting()

	router := gin.New()
	router.GET("/api/downloads/:id/details", DownloadsDetails(store, s, nil))

	req := httptest.NewRequest("GET", "/api/downloads/notanumber/details", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
}

func TestDownloadsUsers_NoAuthStore(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)

	router := gin.New()
	router.GET("/api/downloads/users", DownloadsUsers(store, nil))

	req := httptest.NewRequest("GET", "/api/downloads/users", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", w.Code)
	}
}

func TestDownloadsListAll_Empty(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)

	router := gin.New()
	router.GET("/api/downloads/all", DownloadsListAll(store, nil, nil, nil))

	req := httptest.NewRequest("GET", "/api/downloads/all", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", w.Code)
	}
}

func TestDownloadParseRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("missing body", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/api/download", bytes.NewReader([]byte(`{}`)))
		c.Request.Header.Set("Content-Type", "application/json")
		parseDownloadRequest(c)
		if w.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", w.Code)
		}
	})

	t.Run("invalid JSON", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/api/download", bytes.NewReader([]byte(`not json`)))
		c.Request.Header.Set("Content-Type", "application/json")
		parseDownloadRequest(c)
		if w.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", w.Code)
		}
	})
}

func TestResolveDownloadClient(t *testing.T) {
	cfg := makeTestConfig(
		config.DownloadClient{ID: "a", Name: "A", Type: "qbittorrent", Default: false},
		config.DownloadClient{ID: "b", Name: "B", Type: "qbittorrent", Default: true},
	)

	t.Run("empty id picks default", func(t *testing.T) {
		dc := resolveDownloadClient(cfg, "")
		if dc == nil || dc.ID != "b" {
			t.Errorf("got %v, want client 'b'", dc)
		}
	})

	t.Run("specific id", func(t *testing.T) {
		dc := resolveDownloadClient(cfg, "a")
		if dc == nil || dc.ID != "a" {
			t.Errorf("got %v, want client 'a'", dc)
		}
	})

	t.Run("unknown id", func(t *testing.T) {
		dc := resolveDownloadClient(cfg, "nonexistent")
		if dc != nil {
			t.Errorf("got %v, want nil", dc)
		}
	})

	t.Run("no clients", func(t *testing.T) {
		empty := &config.Config{}
		dc := resolveDownloadClient(empty, "")
		if dc != nil {
			t.Errorf("got %v, want nil", dc)
		}
	})
}

func TestParseMagnetTrackers_Empty(t *testing.T) {
	if got := parseMagnetTrackers(""); got != nil {
		t.Errorf("expected nil, got %v", got)
	}
}

func TestParseMagnetTrackers_WithTrackers(t *testing.T) {
	got := parseMagnetTrackers("magnet:?xt=urn:btih:abc&tr=udp://tracker.example.com:1337&tr=https://tracker2.example.com")
	if len(got) != 2 {
		t.Fatalf("expected 2 trackers, got %d: %v", len(got), got)
	}
	if got[0] != "udp://tracker.example.com:1337" {
		t.Errorf("tracker[0] = %q", got[0])
	}
}

func TestParseMagnetTrackers_NoQuery(t *testing.T) {
	got := parseMagnetTrackers("magnet:?xt=urn:btih:abc")
	if len(got) != 0 {
		t.Errorf("expected 0 trackers, got %d", len(got))
	}
}

func TestParseMagnetTrackers_BadQuery(t *testing.T) {
	got := parseMagnetTrackers("magnet:?%zz")
	if got != nil {
		t.Errorf("expected nil for bad query, got %v", got)
	}
}

func TestEnrichETA_NilStreamer(t *testing.T) {
	d := &downloads.Download{InfoHash: "abc", FileSize: 1000, ETA: 42, DownRate: 7}
	enrichETA(d, nil)
	if d.ETA != 42 || d.DownRate != 7 {
		t.Errorf("nil streamer should skip enrich: ETA=%d DownRate=%d", d.ETA, d.DownRate)
	}
}

func TestEnrichETA_EmptyHash(t *testing.T) {
	s := streamer.NewForTesting()
	d := &downloads.Download{InfoHash: "", FileSize: 1000, ETA: 42, DownRate: 7}
	enrichETA(d, s)
	if d.ETA != 42 || d.DownRate != 7 {
		t.Errorf("empty hash should skip enrich: ETA=%d DownRate=%d", d.ETA, d.DownRate)
	}
}

func TestEnrichETA_InvalidHash(t *testing.T) {
	s := streamer.NewForTesting()
	d := &downloads.Download{InfoHash: "nothex", FileSize: 1000, ETA: 42, DownRate: 7}
	enrichETA(d, s)
	if d.ETA != 42 || d.DownRate != 7 {
		t.Errorf("invalid hash should skip enrich: ETA=%d DownRate=%d", d.ETA, d.DownRate)
	}
}

func TestEnrichETAList_NilStreamer(t *testing.T) {
	enrichETAList(nil, nil) // must not panic with a nil list/streamer
	list := []downloads.Download{{InfoHash: "abc", FileSize: 1000, ETA: 5, DownRate: 9}}
	enrichETAList(list, nil)
	if list[0].ETA != 5 || list[0].DownRate != 9 {
		t.Errorf("nil streamer should leave the list untouched: %+v", list[0])
	}
}

func TestMarkPromoted_EmptyDir(t *testing.T) {
	markPromoted(nil, "")
}

func TestMarkPromoted_CompletedOutside(t *testing.T) {
	list := []downloads.Download{
		{Status: downloads.StatusCompleted, FilePath: "/mnt/library/movie.mkv"},
	}
	markPromoted(list, "/mnt/downloads")
	if !list[0].Promoted {
		t.Error("expected promoted to be true for completed file outside download dir")
	}
}

func TestMarkPromoted_CompletedInside(t *testing.T) {
	list := []downloads.Download{
		{Status: downloads.StatusCompleted, FilePath: "/mnt/downloads/movie.mkv"},
	}
	markPromoted(list, "/mnt/downloads")
	if list[0].Promoted {
		t.Error("expected promoted to be false for file inside download dir")
	}
}

func TestDownloadsBatchCreate_Success(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)

	router := gin.New()
	router.POST("/api/downloads/batch", DownloadsBatchCreate(store, nil))

	body := map[string]interface{}{
		"infoHash": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"magnet":   "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"name":     "Test Torrent",
		"files": []map[string]interface{}{
			{"fileIndex": 0, "filePath": "a.mkv", "fileSize": 100},
			{"fileIndex": 1, "filePath": "b.mkv", "fileSize": 200},
		},
	}
	b, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/api/downloads/batch", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200; body: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Created  []downloads.Download `json:"created"`
		Requeued int                  `json:"requeued"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Created) != 2 {
		t.Errorf("created = %d, want 2", len(resp.Created))
	}
}

func TestDownloadsResume_Success(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)
	d, err := store.Create(context.Background(), downloads.Download{
		InfoHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Magnet:   "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Name:     "Test Torrent",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetStatus(context.Background(), 0, d.ID, downloads.StatusPaused); err != nil {
		t.Fatal(err)
	}

	router := gin.New()
	router.PATCH("/api/downloads/:id/resume", DownloadsResume(store))

	req := httptest.NewRequest("PATCH", "/api/downloads/"+strconv.Itoa(d.ID)+"/resume", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusNoContent {
		t.Errorf("status = %d, want 204; body: %s", w.Code, w.Body.String())
	}
}
