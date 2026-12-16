package handlers

import (
	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/transcode"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPlaybackControlOwnership(t *testing.T) {
	mgr, err := transcode.NewHLSManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Stop()
	id := "p1-3e24e87f-4ca9-4a44-b9f4-c447cba3eb13"
	call := func(uid int, action string, code int, status string) {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/api/stream/playback?playback="+id+"&action="+action, nil)
		if uid > 0 {
			c.Set("auth.claims", &auth.Claims{UserID: uid})
		}
		PlaybackControl(mgr)(c)
		c.Writer.WriteHeaderNow()
		if w.Code != code || !strings.Contains(w.Body.String(), status) {
			t.Fatalf("%s: got %d %s", action, w.Code, w.Body.String())
		}
	}
	call(0, "start", 403, "")
	call(1, "start", 200, "ready")
	call(2, "passive", 409, "")
	call(2, "start", 409, "")
	call(2, "status", 200, "unknown")
	call(2, "release", 204, "")
	call(1, "status", 200, "ready")
	call(1, "bad", 400, "")
	call(1, "release", 204, "")
	call(1, "start", 409, "")
	id = "p1-123"
	call(1, "start", 400, "")
	id = "p1-" + strings.Repeat("b", 32)
	call(1, "passive", 200, "ready")
}
