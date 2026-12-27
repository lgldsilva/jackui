package handlers

import (
	"encoding/json"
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
	for _, option := range []string{`"priority":"high",`, `"queueTop":true,`, `"upLimit":20,`, `"downLimit":20,`} {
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
