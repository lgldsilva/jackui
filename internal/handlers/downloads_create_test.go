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

const addHash = "aabbccddeeff00112233445566778899aabbccdd"

func postAdd(t *testing.T, store *downloads.Store, path, fields string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/downloads", DownloadsCreate(store, nil))
	r.POST("/api/downloads/batch", DownloadsBatchCreate(store, nil))
	w := httptest.NewRecorder()
	body := `{"infoHash":"` + addHash + `","magnet":"magnet:?xt=urn:btih:` + addHash + `","name":"Pack"` + fields + `}`
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
	return w
}

func TestDownloadsAddOptions(t *testing.T) {
	const options = `,"category":"Movies","priority":"high","seedAfter":true,"paused":true,"downLimit":1024,"upLimit":0`
	for path, file := range map[string]string{
		"/api/downloads":       `,"fileIndex":-2`,
		"/api/downloads/batch": `,"files":[{"fileIndex":0},{"fileIndex":1,"filePath":"b.mkv","fileSize":9}]`,
	} {
		t.Run(path, func(t *testing.T) {
			store := newDownloadsStore(t)
			if w := postAdd(t, store, path, file+options); w.Code != http.StatusOK {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			rows, err := store.ListAll(t.Context())
			if err != nil || len(rows) == 0 {
				t.Fatal(rows, err)
			}
			for _, d := range rows {
				if d.Status != downloads.StatusPaused || d.Priority != downloads.PriorityHigh || !d.SeedAfter || d.Category != "Movies" {
					t.Errorf("row = %+v", d)
				}
			}
			down, up, err := store.EffectiveLimits(t.Context(), addHash)
			if err != nil || down != 1024 || up != 0 {
				t.Errorf("limits = %d %d, %v", down, up, err)
			}
			// An older client names none of them: the row starts, the rest stays.
			w := postAdd(t, store, path, file)
			if w.Code != http.StatusOK {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			again, err := store.ListAll(t.Context())
			if err != nil || len(again) != len(rows) {
				t.Fatal(again, err)
			}
			for _, d := range again {
				if d.Status != downloads.StatusQueued || d.Priority != downloads.PriorityHigh || !d.SeedAfter || d.Category != "Movies" {
					t.Errorf("row after the plain request = %+v", d)
				}
			}
			if down, _, _ := store.EffectiveLimits(t.Context(), addHash); down != 1024 {
				t.Errorf("limit after the plain request = %d", down)
			}
		})
	}
}

func TestDownloadsAddDefaults(t *testing.T) {
	store := newDownloadsStore(t)
	w := postAdd(t, store, "/api/downloads", `,"fileIndex":3,"filePath":"x.mkv","fileSize":7,"tracker":"trk"`)
	var got downloads.Download
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got.Status != downloads.StatusQueued || got.Priority != downloads.PriorityNormal || got.SeedAfter ||
		got.FileIndex != 3 || got.FilePath != "x.mkv" || got.FileSize != 7 || got.Tracker != "trk" {
		t.Errorf("row = %+v", got)
	}
}

func TestDownloadsAddRefusesOptions(t *testing.T) {
	const batch, one = "/api/downloads/batch", "/api/downloads"
	store := newDownloadsStore(t)
	for _, tc := range []struct{ path, fields, want string }{
		{one, `,"sequential":true`, "not supported yet: sequential"},
		{one, `,"firstLastPiece":false`, "not supported yet: firstLastPiece"},
		{one, `,"stopCondition":"metadata"`, "not supported yet: stopCondition"},
		{one, `,"contentLayout":"original"`, "not supported yet: contentLayout"},
		{one, `,"skipChecking":true`, "not supported yet: skipChecking"},
		{batch, `,"files":[{"fileIndex":0}],"tags":[]`, "not supported yet: tags"},
		{batch, `,"files":[{"fileIndex":0,"priority":"high"}]`, "not supported yet: files.priority"},
		{batch, `,"files":[]`, "files must not be empty"},
		{batch, `,"files":[{"fileIndex":-3}]`, "invalid fileIndex"},
		{one, `,"paused":true,"queueTop":true`, "no place in the queue"},
		{one, `,"priority":"now"`, "invalid priority"},
		{one, `,"downLimit":-1`, "invalid rate limit"},
	} {
		w := postAdd(t, store, tc.path, tc.fields)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s %s: %d %s", tc.path, tc.fields, w.Code, w.Body)
		}
	}
	if w := postAdd(t, store, one, `,"sequential":null`); w.Code != http.StatusOK {
		t.Errorf("null is not asking: %d %s", w.Code, w.Body)
	}
	if rows, err := store.ListAll(t.Context()); err != nil || len(rows) != 1 {
		t.Errorf("%d rows, %v", len(rows), err)
	}
}
