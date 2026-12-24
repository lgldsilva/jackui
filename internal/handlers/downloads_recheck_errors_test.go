package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

func recheckRow(t *testing.T, magnet string) (*downloads.Store, int) {
	t.Helper()
	store := dedupStore(t)
	d, err := store.Create(context.Background(), downloads.Download{
		UserID: 1, InfoHash: hgAValidHash, Name: "x", Magnet: magnet,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	return store, d.ID
}

func runRecheck(t *testing.T, store *downloads.Store, s *streamer.Streamer, id int) *httptest.ResponseRecorder {
	t.Helper()
	c, w := dedupCtx(t, 1, "alice", "")
	c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(id)}}
	DownloadsRecheck(store, s)(c)
	return w
}

// A stored source the streamer refuses (not a fetch failure) used to come back
// verbatim.
func TestDownloadsRecheck_LoadFailureIsGeneric(t *testing.T) {
	logs := captureLog(t)
	store, id := recheckRow(t, "bogus-source/PASSKEY123/announce")

	w := runRecheck(t, store, streamer.NewForTesting(), id)

	const want = `{"code":"bad_gateway","error":"failed to load torrent"}`
	if w.Code != http.StatusBadGateway || w.Body.String() != want {
		t.Fatalf("status %d body %s, want 502 %s", w.Code, w.Body.String(), want)
	}
	if !strings.Contains(logs.String(), "unsupported source") || strings.Contains(logs.String(), "PASSKEY123") {
		t.Errorf("load failure detail should be in the server log without the source, got %q", logs.String())
	}
}

func recheckErrCtx(t *testing.T) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/downloads/7/recheck", nil)
	return c, w
}

// Storage errors from re-hashing name on-disk paths; only fixed texts may
// reach the client.
func TestRespondRecheckError(t *testing.T) {
	pathErr := fmt.Errorf("reading piece 3: open /data/streams/SECRETDIR/film.mkv: permission denied")
	cases := []struct {
		name string
		err  error
		code int
		msg  string
	}{
		{"storage error", pathErr, http.StatusBadGateway, "recheck failed"},
		{"wrapped not active", fmt.Errorf("x: %w", streamer.ErrTorrentNotActive), http.StatusBadGateway, "torrent not active"},
		{"limiter closed", streamer.ErrVerifyLimiterClosed, http.StatusServiceUnavailable, "server shutting down"},
		{"index out of range", errors.New("file index 9 out of range"), http.StatusBadGateway, "recheck failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLog(t)
			c, w := recheckErrCtx(t)
			respondRecheckError(c, 7, tc.err)
			want := fmt.Sprintf(`{"code":%q,"error":%q}`, codeFor(tc.code), tc.msg)
			if w.Code != tc.code || w.Body.String() != want {
				t.Fatalf("status %d body %s, want %d %s", w.Code, w.Body.String(), tc.code, want)
			}
			if strings.Contains(w.Body.String(), "SECRETDIR") {
				t.Fatal("path leaked to the client")
			}
			if !strings.Contains(logs.String(), "recheck") {
				t.Errorf("detail should be logged, got %q", logs.String())
			}
		})
	}
}

func TestRespondRecheckError_ClientGone(t *testing.T) {
	c, w := recheckErrCtx(t)
	ctx, cancel := context.WithCancel(c.Request.Context())
	cancel()
	c.Request = c.Request.WithContext(ctx)
	respondRecheckError(c, 7, context.Canceled)
	if c.Writer.Status() != 499 || w.Body.Len() != 0 {
		t.Fatalf("client gone: status %d body %q, want bodiless 499", c.Writer.Status(), w.Body.String())
	}
}

// Database failures after the re-hash answer a fixed text; the driver's
// message (SQL, constraint names) stays in the log.
func TestRespondRecheckInternal(t *testing.T) {
	logs := captureLog(t)
	c, w := recheckErrCtx(t)
	respondRecheckInternal(c, 7, "reset progress", errors.New(`pq: relation "downloads" SECRET`))
	const want = `{"code":"internal_error","error":"recheck: internal error"}`
	if w.Code != http.StatusInternalServerError || w.Body.String() != want {
		t.Fatalf("status %d body %s, want 500 %s", w.Code, w.Body.String(), want)
	}
	if !strings.Contains(logs.String(), "reset progress") || !strings.Contains(logs.String(), "SECRET") {
		t.Errorf("detail should be logged, got %q", logs.String())
	}
}

func codeFor(status int) string {
	switch status {
	case http.StatusServiceUnavailable:
		return "service_unavailable"
	case http.StatusInternalServerError:
		return "internal_error"
	}
	return "bad_gateway"
}
