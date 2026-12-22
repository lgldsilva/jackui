package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

func TestDownloadsList_DisplayState(t *testing.T) {
	store := newDownloadsStore(t)
	ctx := context.Background()
	const pack = "0123456789abcdef0123456789abcdef01234567"
	add := func(hash string, file int, status string) {
		d, err := store.Create(ctx, downloads.Download{InfoHash: hash, FileIndex: file, Magnet: "m", Name: "n", FileSize: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetStatus(ctx, 0, d.ID, status); err != nil {
			t.Fatal(err)
		}
	}
	add(pack, 0, downloads.StatusCompleted)
	add(pack, 1, downloads.StatusDownloading)
	add("not-hex", 0, downloads.StatusPaused)

	for name, s := range map[string]*streamer.Streamer{"streaming off": nil, "nothing loaded": streamer.NewForTesting()} {
		r := gin.New()
		r.GET("/api/downloads", DownloadsList(store, s, nil, nil, ""))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/downloads", nil))
		var rows []struct {
			InfoHash, Status, DisplayState string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 3 {
			t.Fatalf("%s: %d %s (%v)", name, w.Code, w.Body, err)
		}
		statuses := map[string]bool{}
		for _, row := range rows {
			statuses[row.Status] = true
			want := "stopped"
			if row.InfoHash == pack {
				want = "downloading"
			}
			if row.DisplayState != want {
				t.Errorf("%s: %s/%s displayState=%q, want %q", name, row.InfoHash, row.Status, row.DisplayState, want)
			}
		}
		if len(statuses) != 3 {
			t.Errorf("%s: status must stay per row, got %v", name, statuses)
		}
	}
}
