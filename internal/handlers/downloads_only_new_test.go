package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/downloads"
)

func newBatchSender(t *testing.T) func(string, string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)
	router := gin.New()
	router.POST("/api/downloads/batch", DownloadsBatchCreate(store, nil))
	return func(opts, files string) *httptest.ResponseRecorder {
		t.Helper()
		body := `{"infoHash":"abc","magnet":"magnet:?xt=urn:btih:abc",` + opts + `"files":[` + files + `]}`
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/downloads/batch", strings.NewReader(body)))
		return w
	}
}

func TestDownloadsBatchCreateOnlyNew(t *testing.T) {
	send := newBatchSender(t)
	const only = `"onlyNew":true,`
	const one = `{"fileIndex":1}`
	const both = one + `,{"fileIndex":2}`
	check := func(w *httptest.ResponseRecorder, created, skipped int) {
		t.Helper()
		var res struct {
			Created  []downloads.Download
			Requeued int
			Skipped  int
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &res) != nil ||
			res.Created == nil || len(res.Created) != created || res.Requeued != 0 || res.Skipped != skipped {
			t.Fatalf("want %d new, %d skipped: HTTP %d %s", created, skipped, w.Code, w.Body)
		}
	}
	check(send(only+`"paused":true,`, one), 1, 0)
	check(send(only, both), 1, 1)
	check(send(only, both), 0, 2)
	for _, option := range []string{`"upLimit":20,`, `"downLimit":20,`, `"queueTopAfter":["x"],`} {
		if w := send(only+option, both); w.Code != http.StatusBadRequest {
			t.Fatalf("torrent-wide option %s returned %d", option, w.Code)
		}
	}
	if w := send(only, one+`,{"fileIndex":-2}`); w.Code != http.StatusBadRequest {
		t.Fatalf("mixed whole-torrent and file request returned %d", w.Code)
	}
}

func TestDownloadsBatchCreateOnlyNewAuto(t *testing.T) {
	send := newBatchSender(t)
	const auto = `{"fileIndex":-1}`
	const only = `"onlyNew":true,`
	first := send(only, auto)
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), `"fileIndex":-1`) {
		t.Fatalf("auto-pick was not enqueued: %s", first.Body)
	}
	second := send(only, auto)
	if second.Code != http.StatusOK || !strings.Contains(second.Body.String(), `"skipped":1`) {
		t.Fatalf("auto-pick was not skipped: %s", second.Body)
	}
	legacy := send("", auto)
	if legacy.Code != http.StatusOK || strings.Contains(legacy.Body.String(), `"skipped"`) ||
		!strings.Contains(legacy.Body.String(), `"requeued":1`) {
		t.Fatalf("legacy behavior changed: %s", legacy.Body)
	}
}

func TestDownloadsBatchCreateOnlyNewReportsIgnoredOptions(t *testing.T) {
	send := newBatchSender(t)
	const opts = `"onlyNew":true,"priority":"high","queueTop":true,"queueTopAfter":["x"],`
	if w := send(opts, `{"fileIndex":1}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"optionsIgnored":false`) ||
		!strings.Contains(w.Body.String(), `"priority":"high"`) {
		t.Fatalf("new torrent: %d %s", w.Code, w.Body)
	}
	if w := send(opts, `{"fileIndex":2}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"optionsIgnored":true`) {
		t.Fatalf("known torrent: %d %s", w.Code, w.Body)
	}
}

func TestRespondKeptDestination(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for name, tc := range map[string]struct {
		err  error
		code int
		body string
	}{
		"several folders": {&downloads.DestConflictError{Dests: []downloads.Dest{{Base: "/m", Subdir: "s"}, {}}}, http.StatusConflict, `"destBase":"/m","destSubdir":"s"`},
		"refused":         {&keptDestinationError{ErrDestinationRefused}, http.StatusForbidden, "error"},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		if !respondKeptDestination(c, tc.err) || w.Code != tc.code || !strings.Contains(w.Body.String(), tc.body) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if respondKeptDestination(nil, nil) || respondKeptDestination(nil, errors.New("db")) {
		t.Error("another error is not about the destination")
	}
	kept := &keptDestinationError{ErrDestinationRefused}
	if !errors.Is(kept, ErrDestinationRefused) || kept.Error() != ErrDestinationRefused.Error() {
		t.Error("the cause is lost")
	}
}
