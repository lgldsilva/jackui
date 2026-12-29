package handlers

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"net/http/httptest"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/library"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/streamer"
)

const incoHash = "0123456789abcdef0123456789abcdef01234567"

// incoAPI is the playback side of the API for one user, in either mode.
type incoAPI struct {
	t   *testing.T
	r   *gin.Engine
	lib *library.Store
}

func newIncoAPI(t *testing.T) incoAPI {
	t.Helper()
	gin.SetMode(gin.TestMode)
	lib, err := library.New(seededPool(t))
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("auth.claims", &auth.Claims{UserID: 1, Role: auth.RoleUser}) }, middleware.Incognito())
	r.POST("/play", func(c *gin.Context) { // what StreamAdd does once the torrent is in
		persistStreamLibrary(c, lib, streamAddReq{Magnet: library.MagnetPrefix + incoHash, Kind: c.DefaultQuery("kind", "video")},
			&streamer.TorrentInfo{InfoHash: incoHash, Name: c.Query("name")})
	})
	r.PUT("/progress", LibraryProgress(lib))
	r.PATCH("/library/:id", LibraryUpdateResume(lib))
	r.DELETE("/incognito", ClearIncognito(lib))
	return incoAPI{t, r, lib}
}

func (a incoAPI) do(incognito bool, method, path, body string) {
	a.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if incognito {
		req.Header.Set("X-JackUI-Incognito", "1")
	}
	w := httptest.NewRecorder()
	a.r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		a.t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
	}
}

func (a incoAPI) entry(public bool) *library.Entry {
	a.t.Helper()
	get := a.lib.GetByHash
	if public {
		get = a.lib.GetByHashPublic
	}
	e, err := get(context.Background(), 1, incoHash)
	if err != nil {
		a.t.Fatal(err)
	}
	return e
}

func (a incoAPI) resume(incognito bool, id int, seconds string) {
	a.t.Helper()
	a.do(incognito, http.MethodPatch, "/library/"+strconv.Itoa(id), `{"resumeSeconds":`+seconds+`,"durationSeconds":2000,"fileIndex":7}`)
}

const progressOf = `{"infoHash":"` + incoHash + `","fileIndex":9,"position":1990,"duration":2000}`

// Regression: one incognito playback turned the normal record incognito, and
// leaving incognito deleted months of progress with it.
func TestIncognito_LeavesTheNormalRecordAlone(t *testing.T) {
	a := newIncoAPI(t)
	a.do(false, http.MethodPost, "/play?name=Normal", "")
	a.resume(false, a.entry(true).ID, "600")
	before := *a.entry(true)

	a.do(true, http.MethodPost, "/play?name=Incognito", "")
	a.resume(true, before.ID, "5") // a player opened before the switch
	a.do(true, http.MethodPut, "/progress", progressOf)
	if now := a.entry(true); now == nil || *now != before {
		t.Fatalf("during the incognito session: %+v, want %+v", now, before)
	}
	a.do(true, http.MethodDelete, "/incognito", "")
	if now := a.entry(true); now == nil || *now != before {
		t.Fatalf("after it: %+v, want %+v", now, before)
	}

	a.do(false, http.MethodPost, "/play?name=Normal", "") // back to normal
	a.resume(false, before.ID, "700")
	if now := a.entry(true); now.ID != before.ID || now.ResumeSeconds != 700 {
		t.Fatalf("back to normal: %+v", now)
	}
}

func TestIncognito_OwnTitleIsTrackedHiddenAndPurged(t *testing.T) {
	a := newIncoAPI(t)
	a.do(true, http.MethodPost, "/play?name=Secret", "")
	a.resume(true, a.entry(false).ID, "300")
	a.do(true, http.MethodPost, "/play?name=Secret", "")
	if e := a.entry(false); e.ResumeSeconds != 300 || a.entry(true) != nil {
		t.Fatalf("incognito record: %+v, public %+v", e, a.entry(true))
	}
	a.do(true, http.MethodDelete, "/incognito", "")
	if e := a.entry(false); e != nil {
		t.Fatalf("still there: %+v", e)
	}
}

// Regression: a native client's heartbeat ignored the mode and left a trace in
// the normal library.
func TestIncognito_ProgressByHash(t *testing.T) {
	a := newIncoAPI(t)
	a.do(true, http.MethodPut, "/progress", progressOf)
	if e := a.entry(false); e == nil || e.ResumeSeconds != 1990 || a.entry(true) != nil {
		t.Fatalf("incognito heartbeat: %+v, public %+v", e, a.entry(true))
	}
}

// The normal session takes the title over as if nobody had opened it before: no trace
// of the incognito one is left, and the cleanup that follows must not take it away.
func TestIncognito_NormalPlaybackTakesOver(t *testing.T) {
	for name, tc := range map[string]struct{ method, path, body string }{
		"opening it":                 {http.MethodPost, "/play?name=Normal", ""},
		"opening it, kind not known": {http.MethodPost, "/play?name=Normal&kind=", ""},
		"native heartbeat":           {http.MethodPut, "/progress", `{"infoHash":"` + incoHash + `","position":50}`},
		"native heartbeat of a file": {http.MethodPut, "/progress", `{"infoHash":"` + incoHash + `","fileIndex":3,"position":50}`},
	} {
		t.Run(name, func(t *testing.T) {
			a := newIncoAPI(t)
			a.do(false, tc.method, tc.path, tc.body) // nothing there before
			want := *a.entry(true)
			if err := a.lib.Delete(t.Context(), want.ID, 1, false); err != nil {
				t.Fatal(err)
			}

			if _, err := a.lib.Upsert(t.Context(), library.UpsertInput{UserID: 1, InfoHash: incoHash, Name: "Secret", Kind: "audio",
				Magnet: library.MagnetPrefix + incoHash + "&dn=Secret", PrimaryFile: 9, TotalSize: 4321, Incognito: true}); err != nil {
				t.Fatal(err)
			}
			a.do(true, http.MethodPut, "/progress", progressOf)
			secret := a.entry(false)

			a.do(false, tc.method, tc.path, tc.body)
			a.do(true, http.MethodDelete, "/incognito", "")
			e := a.entry(true)
			if e == nil {
				t.Fatal("the normal record was purged with the incognito one")
			}
			if !e.AddedAt.After(secret.AddedAt) {
				t.Errorf("added at %v, incognito at %v", e.AddedAt, secret.AddedAt)
			}
			got := *e
			got.ID, got.AddedAt, got.LastPlayedAt = want.ID, want.AddedAt, want.LastPlayedAt
			if got != want {
				t.Fatalf("kept what incognito left:\n%+v, want\n%+v", got, want)
			}
		})
	}
}
