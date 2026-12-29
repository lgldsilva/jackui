package driveplayback

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/streamer"
)

func TestRecheckMissingOwnFile(t *testing.T) {
	db := dbtest.NewFailRowsDBQueries(t, dbtest.QueryResult{Match: sqlFileRows, Rows: [][]any{{other, 0, false, false, "/gone"}}})
	g := Guard{Config: Config{DB: db.DB}, presence: newPresence(func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }),
		grants: &fakeGrants{[]error{nil, publicationintent.ErrAuthorizationRefused}}}
	q := question{user: other, target: of(hashA, 0), copies: []driveCopy{{path: "/drive/file", dests: []destination{{account: "a", logical: "l"}}}}}
	if ok, err := g.allowed(t.Context(), q, true); err != nil || !ok {
		t.Fatal(ok, err)
	}
	check := g.recheck(q)
	if first, later := check(t.Context()), check(t.Context()); !first || later {
		t.Fatal("missing download kept the response open after revocation")
	}
	g.Edge = true
	check = g.recheck(q)
	if first, later := check(t.Context()), check(t.Context()); !first || !later {
		t.Fatal("edge must still accept a download on the primary")
	}
}

func TestLinkedDriveExport(t *testing.T) {
	db := dbtest.NewFailRowsDBQueries(t,
		dbtest.QueryResult{Match: sqlFileRows, Rows: [][]any{{other, 0, false, true, "/drive/file"}}},
		dbtest.QueryResult{Match: sqlDestinations, Rows: [][]any{{"a", "l", "/drive"}}})
	g := Guard{Config: Config{DB: db.DB, Streamer: streamer.NewForTesting()}, recent: newMemory(),
		grants: &fakeGrants{[]error{nil, publicationintent.ErrAuthorizationRefused}}}
	r := gin.New()
	r.GET(fileRoute, func(c *gin.Context) { c.Set("auth.claims", &auth.Claims{UserID: other}) }, g.Middleware(), func(c *gin.Context) { c.Status(http.StatusOK) })
	for _, want := range []int{http.StatusOK, http.StatusForbidden} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/api/stream/"+hashA+"/0?download=1", nil))
		if w.Code != want {
			t.Fatalf("export = %d, want %d", w.Code, want)
		}
	}
}

func TestExportSharedActiveSource(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "movie")
	if err := os.WriteFile(path, []byte("movie"), 0600); err != nil {
		t.Fatal(err)
	}
	info := metainfo.Info{PieceLength: 16384}
	if err := info.BuildFromFilePath(path); err != nil {
		t.Fatal(err)
	}
	raw, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: raw}
	s, err := streamer.NewOfflineForTesting(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.SetFileLayoutResolver(func(metainfo.Hash, []string) map[int]string { return map[int]string{0: path} })
	if _, err := s.AddMetainfo(t.Context(), mi); err != nil {
		t.Fatal(err)
	}
	q := target{hash: mi.HashInfoBytes(), export: true}
	if s.SourcePath(q.hash, 0).Path != path {
		t.Fatal("expected active Drive file")
	}
	for _, only := range []bool{false, true} {
		rows := [][]any{{other, 0, false, false, "/local/movie"}}
		if !only {
			rows = append(rows, []any{owner, 0, true, false, path})
		}
		db := dbtest.NewFailRowsDBQueries(t,
			dbtest.QueryResult{Match: sqlFileRows, Rows: rows},
			dbtest.QueryResult{Match: "bool_and", Rows: [][]any{{only}}},
			dbtest.QueryResult{Match: sqlDestinations, Rows: [][]any{{"a", "l", root}}})
		store, err := downloads.New(db.DB)
		if err != nil {
			t.Fatal(err)
		}
		g := Guard{Config: Config{DB: db.DB, Streamer: s, Downloads: store}}
		got, err := g.exportCopies(t.Context(), q, other)
		if err != nil || (len(got) > 0) != only {
			t.Errorf("only owner=%v: active source requires grant=%v, %v", only, len(got) > 0, err)
		}
	}
}
