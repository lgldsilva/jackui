package handlers

import (
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// An unknown id is a missing resource, answered 404 like every other
// /api/downloads/:id route — not a 400 validation failure.
func TestDownloadsPromote_UnknownIDIs404(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/api/downloads/:id/promote", DownloadsPromote(PromoteDeps{Store: hgAStore(t), Streamer: streamer.NewForTesting(), SharedDir: t.TempDir()}))

	w := hgADo(router, "POST", "/api/downloads/999999/promote", []byte("{}"))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status=%d want 404; body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), errDownloadNotFound) {
		t.Fatalf("body=%s, want error %q", w.Body.String(), errDownloadNotFound)
	}
}
