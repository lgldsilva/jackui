package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/streamer"
)

type favAPI struct {
	t      *testing.T
	router *gin.Engine
	fs     *streamer.FavoritesStore
}

func newFavAPI(t *testing.T) favAPI {
	t.Helper()
	gin.SetMode(gin.TestMode)
	s := newStreamerWithFavs(t)
	r := gin.New()
	r.Use(middleware.RevealHidden(), middleware.Incognito())
	r.POST("/favorite", StreamFavorite(s))
	r.DELETE("/favorite/:name", StreamUnfavorite(s))
	r.PATCH("/favorite/:name/folder", FavoriteMoveToFolder(s))
	r.POST("/batch/remove", FavoritesBatchRemove(s))
	r.POST("/batch/folder", FavoritesBatchSetFolder(s))
	r.POST("/folders", FolderCreate(s))
	r.PATCH("/folders/:id", FolderPatch(s))
	return favAPI{t, r, s.Favorites()}
}

func (a favAPI) do(method, path, body string, reveal bool) (int, map[string]any) {
	a.t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	if reveal {
		req.Header.Set("X-JackUI-Reveal-Hidden", "1")
	}
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	out := map[string]any{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func (a favAPI) folder(name string, hidden bool) int {
	a.t.Helper()
	fl, err := a.fs.CreateFolder(context.Background(), 0, name, nil, hidden)
	if err != nil {
		a.t.Fatal(err)
	}
	return fl.ID
}

// folderOf returns the favorite's folder id: 0 = root, -1 = no such favorite.
func (a favAPI) folderOf(name string) int {
	a.t.Helper()
	list, err := a.fs.List(context.Background(), 0, false, true)
	if err != nil {
		a.t.Fatal(err)
	}
	for _, f := range list {
		if f.Name == name {
			if f.FolderID == nil {
				return 0
			}
			return *f.FolderID
		}
	}
	return -1
}

func TestStreamFavoriteFilesByCategoryOrPick(t *testing.T) {
	a := newFavAPI(t)
	movies := a.folder("Movies", false)
	box := a.folder("Box", false)
	if code, out := a.do("POST", "/favorite", `{"name":"a","category":"Movies/HD"}`, false); code != 200 || out["folderKept"] != false {
		t.Fatalf("category add = %d %v", code, out)
	}
	a.do("POST", "/favorite", fmt.Sprintf(`{"name":"b","category":"Movies","folder":{"id":%d}}`, box), false)
	a.do("POST", "/favorite", `{"name":"c","category":"Movies","folder":{"id":null}}`, false)
	a.do("POST", "/favorite", `{"name":"old client"}`, false)
	for name, want := range map[string]int{"a": movies, "b": box, "c": 0, "old client": 0} {
		if got := a.folderOf(name); got != want {
			t.Errorf("%s in folder %d, want %d", name, got, want)
		}
	}
}

func TestFavoriteUnknownFolderIsBadRequest(t *testing.T) {
	a := newFavAPI(t)
	id := a.folder("Mine", false)
	a.do("POST", "/favorite", `{"name":"a"}`, false)
	for _, r := range [][3]string{
		{"POST", "/favorite", `{"name":"new","folder":{"id":99999}}`},
		{"PATCH", "/favorite/a/folder", `{"folderId":99999}`},
		{"POST", "/batch/folder", `{"names":["a"],"folderId":99999}`},
		{"POST", "/folders", `{"name":"sub","parentId":99999}`},
		{"PATCH", fmt.Sprintf("/folders/%d", id), `{"name":"Renamed","parentId":99999}`},
	} {
		if code, _ := a.do(r[0], r[1], r[2], false); code != http.StatusBadRequest {
			t.Errorf("%s %s = %d, want 400", r[0], r[1], code)
		}
	}
	if a.folderOf("new") != -1 || a.folderOf("a") != 0 {
		t.Error("a refused request wrote something")
	}
	if fl, err := a.fs.GetFolder(context.Background(), 0, id); err != nil || fl.Name != "Mine" {
		t.Errorf("folder renamed by a refused patch: %+v %v", fl, err)
	}
}

func TestVeiledFavoriteSurvivesClosedCurtain(t *testing.T) {
	a := newFavAPI(t)
	vault, open := a.folder("Vault", true), a.folder("Open", false)
	a.do("POST", "/favorite", fmt.Sprintf(`{"name":"s","folder":{"id":%d}}`, vault), true)

	move := fmt.Sprintf(`{"folderId":%d}`, open)
	batch := fmt.Sprintf(`{"names":["s"],"folderId":%d}`, open)
	pick := fmt.Sprintf(`{"name":"s","folder":{"id":%d}}`, open)
	for _, r := range []struct {
		method, path, body string
		reportsKept        bool
	}{
		{"POST", "/favorite", pick, true},
		{"PATCH", "/favorite/s/folder", move, true},
		{"POST", "/batch/folder", batch, true},
		{"DELETE", "/favorite/s", "", false},
		{"POST", "/batch/remove", `{"names":["s"]}`, false},
	} {
		code, out := a.do(r.method, r.path, r.body, false)
		if code != http.StatusOK || (out["folderKept"] == true) != r.reportsKept {
			t.Errorf("%s %s = %d %v", r.method, r.path, code, out)
		}
		if got := a.folderOf("s"); got != vault {
			t.Fatalf("%s %s moved the veiled favorite to %d", r.method, r.path, got)
		}
	}
	if code, out := a.do("POST", "/batch/folder", batch, true); code != 200 || out["folderKept"] != false || a.folderOf("s") != open {
		t.Errorf("revealed move = %d %v, folder %d", code, out, a.folderOf("s"))
	}
}

// Indexer titles carry slashes and stray spaces; the batch routes take names as
// opaque keys in the body.
func TestBatchMatchesNamesByteForByte(t *testing.T) {
	a := newFavAPI(t)
	box := a.folder("Box", false)
	name := " Movie AC3/DTS "
	quoted, _ := json.Marshal(name)
	a.do("POST", "/favorite", fmt.Sprintf(`{"name":%s}`, quoted), false)
	a.do("POST", "/batch/folder", fmt.Sprintf(`{"names":[%s],"folderId":%d}`, quoted, box), false)
	if got := a.folderOf(name); got != box {
		t.Errorf("folder = %d, want %d", got, box)
	}
	a.do("POST", "/batch/remove", fmt.Sprintf(`{"names":[%s]}`, quoted), false)
	if a.folderOf(name) != -1 {
		t.Error("favorite not removed")
	}
}

// Regression: watching for five minutes in incognito left the title in the favorites.
func TestStreamFavoriteRefusesAutomaticInIncognito(t *testing.T) {
	a := newFavAPI(t)
	for _, tc := range []struct {
		name, reason, incognito string
		code                    int
	}{
		{"watched in incognito", "auto-5min", "1", http.StatusForbidden},
		{"picked in incognito", "manual", "1", http.StatusOK},
		{"picked, old client", "", "1", http.StatusOK},
		{"watched", "auto-5min", "", http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodPost, "/favorite", bytes.NewBufferString(fmt.Sprintf(`{"name":%q,"reason":%q}`, tc.name, tc.reason)))
		req.Header.Set("X-JackUI-Incognito", tc.incognito)
		w := httptest.NewRecorder()
		a.router.ServeHTTP(w, req)
		if kept := a.folderOf(tc.name) == 0; w.Code != tc.code || kept != (tc.code == http.StatusOK) {
			t.Errorf("%s: %d, kept %v, want %d", tc.name, w.Code, kept, tc.code)
		}
	}
}
