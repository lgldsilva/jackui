package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/jackett"
	"github.com/lgldsilva/jackui/internal/streamer"
)

type previewResolver struct {
	err   error
	saved *int
}

func (r previewResolver) SaveMetainfo(_ *metainfo.MetaInfo) error { (*r.saved)++; return r.err }

func (r previewResolver) ResolveMetainfo(ctx context.Context, source string) (metainfo.Hash, error) {
	m, _ := metainfo.ParseMagnetUri(source)
	if _, ok := ctx.Deadline(); !ok {
		return metainfo.Hash{}, errors.New("no deadline")
	}
	return m.InfoHash, r.err
}
func (previewResolver) CachedFiles(metainfo.Hash) []streamer.FileInfo {
	return []streamer.FileInfo{{Path: "Ep.mkv"}}
}

func TestResolveStreamFiles(t *testing.T) {
	magnet := `{"magnet":"magnet:?xt=urn:btih:` + strings.Repeat("a", 40) + `&dn=Season"}`
	for _, tc := range []struct {
		body string
		err  error
		code int
	}{
		{"{", nil, 400}, {`{"magnet":"http://example.invalid"}`, nil, 400},
		{magnet, errors.New("private detail"), 504}, {magnet, nil, 200},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		ResolveStreamFiles(previewResolver{err: tc.err}, nil)(c)
		if w.Code != tc.code || strings.Contains(w.Body.String(), "private detail") || (w.Code == 200 && !strings.Contains(w.Body.String(), "Ep.mkv")) {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
}

func TestPreviewJackettFiles(t *testing.T) {
	b, err := bencode.Marshal(metainfo.Info{Name: "Season", PieceLength: 16, Pieces: make([]byte, 20), Files: []metainfo.FileInfo{
		{Length: 2, Path: []string{"notes.txt"}}, {Length: 5, Path: []string{"S01E01.mkv"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{InfoBytes: b, Announce: "https://tracker.invalid/private-code"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("apikey") != "fixture" {
			w.WriteHeader(403)
			return
		}
		_ = mi.Write(w)
	}))
	defer srv.Close()
	saved := 0
	handler := ResolveStreamFiles(previewResolver{saved: &saved}, jackett.New(srv.URL, "fixture"))
	for _, path := range []string{"/dl/demo/?path=abc", "/api/config", "/dl/../api", "/dl/demo?apikey=foreign"} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/", strings.NewReader(`{"url":"`+srv.URL+path+`"}`))
		handler(c)
		if path != "/dl/demo/?path=abc" {
			if w.Code != 400 {
				t.Fatalf("%s: %d", path, w.Code)
			}
			continue
		}
		var res struct{ Files []streamer.FileInfo }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil {
			t.Fatal(w.Body)
		}
		if strings.Contains(w.Body.String(), "private-code") || strings.Contains(w.Body.String(), "fixture") {
			t.Fatal("private data leaked")
		}
		if len(res.Files) != 2 || res.Files[1].Index != 1 || !res.Files[1].IsVideo || res.Files[1].Size != 5 {
			t.Fatalf("%+v", res.Files)
		}
	}
	if saved != 0 {
		t.Fatal("preview persisted torrent")
	}
	for _, hash := range []string{strings.Repeat("a", 40), mi.HashInfoBytes().HexString()} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/", strings.NewReader(`{"url":"`+srv.URL+`/dl/demo/","pinHash":"`+hash+`"}`))
		handler(c)
		if hash == mi.HashInfoBytes().HexString() {
			if w.Code != 200 || saved != 1 {
				t.Fatal("expected cached metainfo")
			}
		} else if w.Code != 409 || saved != 0 {
			t.Fatal("must not cache a changed source")
		}
	}
}
