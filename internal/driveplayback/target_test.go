package driveplayback

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestTargetOfARequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	file, hls := of(hashA, 3), of(hashA, 3)
	hls.hls = true
	art := of(hashA, 0)
	art.art = true
	none := target{}
	for _, tc := range []struct {
		method, route, path string
		want                target
	}{
		{"GET", "/api/stream/:hash/:file", "/api/stream/" + hashA + "/3", file},
		{"HEAD", "/api/stream/:hash/:file", "/api/stream/" + hashA + "/3", file},
		{"GET", "/api/stream/:hash/:file", "/api/stream/" + hashA + "/3?download=1", none},
		{"GET", "/api/stream/:hash/:file", "/api/stream/" + hashA + "/3?download=0", file},
		{"GET", "/api/stream/thumb/:hash/:file", "/api/stream/thumb/" + hashA + "/3?download=1", file},
		{"POST", "/api/stream/:hash/:file", "/api/stream/" + hashA + "/3", none},
		{"GET", "/api/stream/:hash/:file", "/api/stream/zz/3", none},
		{"GET", "/api/stream/:hash/:file", "/api/stream/" + hashA + "/x", none},
		{"GET", "/api/stream/info/:hash", "/api/stream/info/" + hashA, none},
		{"GET", "/api/stream/art/:hash", "/api/stream/art/" + hashA, art},
		{"GET", "/api/stream/hls/:hash/:file/:seg", "/api/stream/hls/" + hashA + "/3/seg_00000.ts", hls},
		{"GET", "/api/subtitles/auto/:hash/:file", "/api/subtitles/auto/" + hashA + "/3", file},
		{"GET", "/api/preview/epub", "/api/preview/epub?hash=" + hashA + "&idx=3", file},
		{"GET", "/api/preview/epub", "/api/preview/epub?hash=" + hashA + "&idx=3&mount=M&path=p", file},
		{"GET", "/api/preview/epub", "/api/preview/epub?mount=M&path=p", none},
		{"GET", "/api/other/:hash/:file", "/api/other/" + hashA + "/3", none},
	} {
		var got target
		r := gin.New()
		r.Handle(tc.method, tc.route, func(c *gin.Context) {
			tg, ok := targetOf(c)
			if ok {
				got = tg
			}
		})
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(tc.method, tc.path, nil))
		if got != tc.want {
			t.Errorf("%s %s: %+v, want %+v", tc.method, tc.path, got, tc.want)
		}
	}
}

func TestNobodyWithoutAnAccount(t *testing.T) {
	f := newFixture(t, false)
	r := gin.New()
	r.GET("/api/stream/:hash/:file", f.g.Middleware(), func(c *gin.Context) { c.Status(http.StatusOK) })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/stream/"+hashA+"/0", nil))
	if w.Code != http.StatusForbidden || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Errorf("%d %v", w.Code, w.Header())
	}
}

// What the handle reads counts when it is Drive's and no plain download put it
// there; the picture of a pack asks once per folder.
func TestWhatTheHandleReads(t *testing.T) {
	f := newFixture(t, false)
	f.destination("lib", drive)
	art := of(hashA, 0)
	art.art = true
	for name, tc := range map[string]struct {
		t    target
		rows []row
		read []string
		want []string
	}{
		"left by a seed that is gone":   {of(hashA, 0), nil, []string{"/drive/lib/a"}, []string{"/drive/lib/a"}},
		"a NAS":                         {of(hashA, 0), nil, []string{"/nas/a"}, nil},
		"the seed itself":               {of(hashA, 0), []row{{keep: true, path: "/drive/lib/a"}}, []string{"/drive/lib/a"}, []string{"/drive/lib/a"}},
		"a plain download put it there": {of(hashA, 0), []row{{path: "/drive/lib"}}, []string{"/drive/lib/a"}, nil},
		"a link and the handle":         {of(hashA, 0), []row{{linked: true, path: "/drive/lib/a"}}, []string{"/drive/lib/a"}, []string{"/drive/lib/a"}},
		"a pack's picture":              {art, nil, []string{"/drive/lib/p/a", "/drive/lib/p/b", "/drive/lib/q/a"}, []string{"/drive/lib/p/a", "/drive/lib/q/a"}},
	} {
		got, err := f.g.drivePaths(t.Context(), tc.t, tc.rows, tc.read)
		if err != nil || len(got)+len(tc.want) > 0 && !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %v %v, want %v", name, got, err, tc.want)
		}
	}
	_ = f.db.Close()
	if _, err := f.g.drivePaths(t.Context(), of(hashA, 0), nil, []string{"/nas/a"}); err == nil {
		t.Error("judged a path without the database")
	}
}

// A download of the whole torrent is a folder: it counts as own like any other.
func TestOwnWholeTorrent(t *testing.T) {
	f := newFixture(t, false)
	f.destination("lib", drive)
	f.row(dl{path: "/drive/lib/m.mkv", keep: true})
	f.row(dl{user: other, file: -2, path: "/bulk/Pack"})
	movie := of(hashA, 0)
	f.want("folder deleted", movie, map[int]bool{other: false})
	f.disk["/bulk/Pack"] = nil
	f.clock = f.clock.Add(presenceFor)
	f.want("folder there", movie, map[int]bool{other: true, owner: false})
}
