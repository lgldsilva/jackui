package handlers

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// missingFileRouter serves both routes with a handler for the files this node
// cannot read, and counts its calls.
func missingFileRouter(s *streamer.Streamer, store *downloads.Store) (*gin.Engine, *int) {
	gin.SetMode(gin.TestMode)
	calls := 0
	missing := func(c *gin.Context) {
		calls++
		c.String(http.StatusTeapot, "elsewhere")
	}
	r := gin.New()
	r.GET("/api/stream/:hash/:file", StreamFileOr(s, store, missing))
	r.GET("/api/preview/comic", PreviewComicManifest(PreviewDeps{Streamer: s, Downloads: store, Missing: missing}))
	return r, &calls
}

func bothFileRoutes(hash string) []string {
	return []string{"/api/stream/" + hash + "/0", "/api/preview/comic?hash=" + hash + "&idx=0"}
}

func TestMissingFileGoesToTheFallback(t *testing.T) {
	r, calls := missingFileRouter(streamer.NewForTesting(), nil)
	for i, p := range bothFileRoutes(strings.Repeat("ab", 20)) {
		if w := previewGET(r, p); w.Code != http.StatusTeapot || w.Body.String() != "elsewhere" || *calls != i+1 {
			t.Errorf("%s: %d %q after %d calls, want only the fallback's answer", p, w.Code, w.Body.String(), *calls)
		}
	}
}

func TestActiveTorrentNeverGoesToTheFallback(t *testing.T) {
	s := streamer.NewForTesting()
	hash, stop := s.SeedActiveForTesting("pack", time.Now())
	defer stop()
	r, calls := missingFileRouter(s, nil)
	for _, p := range bothFileRoutes(hash.HexString()) {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.Header.Set("If-None-Match", "*") // the stream answers without reading pieces
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if *calls != 0 || w.Code == http.StatusNotFound {
			t.Errorf("%s: %d with %d calls, want this node to answer", p, w.Code, *calls)
		}
	}
}

func TestFinishedFileOnDiskNeverGoesToTheFallback(t *testing.T) {
	store := newDownloadsStore(t)
	file := filepath.Join(t.TempDir(), "bundle.cbz")
	writeZipFile(t, file, map[string][]byte{"p1.jpg": []byte("j")})
	d, err := store.Create(t.Context(), downloads.Download{UserID: 0, InfoHash: hgBHexHash, FileIndex: 0, Magnet: "m", Name: "bundle.cbz", FilePath: file})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetStatus(t.Context(), 0, d.ID, downloads.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	r, calls := missingFileRouter(streamer.NewForTesting(), store)
	for _, p := range bothFileRoutes(hgBHexHash) {
		if w := previewGET(r, p); w.Code != http.StatusOK || *calls != 0 {
			t.Errorf("%s: %d with %d calls, want the file on this disk", p, w.Code, *calls)
		}
	}
}
