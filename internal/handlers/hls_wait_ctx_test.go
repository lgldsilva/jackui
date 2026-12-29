package handlers

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transcode"
)

// A client that disconnected while the first segment encodes gets no answer
// and no stall diagnosis: the wait returns on the request context.
func TestWaitForMasterPlaylist_ClientGone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c.Request = httptest.NewRequest("GET", "/", nil).WithContext(ctx)

	hc := &hlsCtx{c: c, s: streamer.NewForTesting()}
	if waitForMasterPlaylist(hc, &transcode.HLSSession{Dir: t.TempDir()}, false) {
		t.Fatal("wait must fail when the client is gone")
	}
	if c.Writer.Written() {
		t.Fatalf("no response expected for a gone client, got %d %s", w.Code, w.Body.String())
	}
}

func TestHLSStallCode(t *testing.T) {
	const enough = 30 << 20
	for _, tc := range []struct {
		name       string
		complete   bool
		peers      int
		downloaded int64
		want       string
	}{
		{"no peers", false, 0, enough, "no_seeds"},
		{"too little data", false, 3, enough - 1, "slow_download"},
		{"enough data", false, 3, enough, "transcode_failed"},
		{"finished download without peers", true, 0, 0, "transcode_failed"},
		{"finished download with peers", true, 3, 0, "transcode_failed"},
	} {
		if got := hlsStallCode(tc.complete, tc.peers, tc.downloaded); got != tc.want {
			t.Errorf("%s: code = %q, want %q", tc.name, got, tc.want)
		}
	}
}
