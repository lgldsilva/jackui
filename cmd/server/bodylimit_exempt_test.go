package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/middleware"
)

// The .torrent upload routes must stay out of the 2 MiB JSON cap (they bound
// themselves via internal/torrentcap); dropping one brings back the 413 on
// real .torrent files. Everything else, look-alikes included, stays capped.
func TestBodyLimitExempt(t *testing.T) {
	cases := map[string]bool{
		"/api/local/upload":      true,
		"/api/stream/add-file":   true,
		"/api/stream/import":     true,
		"/api/stream/import/x":   false,
		"/api/stream/add":        false,
		"/api/stream/favorite":   false,
		"/api/stream/add-file/x": false,

		"/api/publication/packs/abc/torrent":   true,
		"/api/publication/packs/abc/seed":      false,
		"/api/publication/packs/a/b/torrent":   false,
		"/api/publication/intents/abc/torrent": false,
	}
	for path, want := range cases {
		if got := bodyLimitExempt(path); got != want {
			t.Errorf("bodyLimitExempt(%q) = %v, want %v", path, got, want)
		}
	}
}

// Through the real middleware: a 3 MiB body reaches the exempt handlers and
// is refused (413) on a capped route.
func TestBodyLimitExemptThroughMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.BodyLimit(middleware.DefaultJSONBodyCap, bodyLimitExempt))
	ok := func(c *gin.Context) { c.Status(http.StatusNoContent) }
	r.POST("/api/stream/add-file", ok)
	r.POST("/api/stream/import", ok)
	r.POST("/api/stream/add", ok)

	body := bytes.Repeat([]byte("x"), 3<<20)
	for path, want := range map[string]int{
		"/api/stream/add-file": http.StatusNoContent,
		"/api/stream/import":   http.StatusNoContent,
		"/api/stream/add":      http.StatusRequestEntityTooLarge,
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body)))
		if w.Code != want {
			t.Errorf("%s: status %d, want %d", path, w.Code, want)
		}
	}
}
