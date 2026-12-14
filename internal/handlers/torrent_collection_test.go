package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/library"
	"github.com/lgldsilva/jackui/internal/streamer"
)

const (
	collHeld  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	collOther = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// playOnly is a request the access policy let in with playback and nothing
// else: an account that may not add torrents.
func playOnly(t *testing.T) (db *sql.DB, uid int, mw gin.HandlerFunc) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db = dbtest.NewDB(t)
	store, err := auth.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if uid, err = store.CreateUser(t.Context(), "visita", "pw-123456789", auth.RoleGuest); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(t.Context(), `INSERT INTO library(user_id, info_hash, magnet, name) VALUES($1,$2,'magnet:?xt=urn:btih:x','held')`, uid, collHeld); err != nil {
		t.Fatal(err)
	}
	svc := access.New(db, nil)
	return db, uid, func(c *gin.Context) {
		auth.SetClaims(c, &auth.Claims{UserID: uid, Username: "visita", Role: auth.RoleGuest})
		c.Set("access.service", svc)
		c.Set("access.permissions", map[string]bool{access.Play: true})
	}
}

// The progress heartbeat creates the library row it does not find. For an
// account limited to its collection that would be the way to add any torrent
// to it — and then to play it.
func TestLibraryProgress_DoesNotGrowACollectionThatCannotAddTorrents(t *testing.T) {
	db, uid, mw := playOnly(t)
	lib, err := library.New(db)
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.PUT("/api/library/progress", mw, LibraryProgress(lib))

	if w := progressDo(router, map[string]any{"infoHash": collOther, "position": 5, "duration": 100}); w.Code != http.StatusForbidden {
		t.Fatalf("new torrent: status %d (%s), want 403", w.Code, w.Body)
	}
	if e, _ := lib.GetByHash(context.Background(), uid, collOther); e != nil {
		t.Fatal("the refused torrent entered the library")
	}
	for _, hash := range []string{collHeld, "local-abc"} {
		if w := progressDo(router, map[string]any{"infoHash": hash, "position": 5, "duration": 100}); w.Code != http.StatusOK {
			t.Errorf("%s: status %d (%s), want 200", hash, w.Code, w.Body)
		}
	}
}

func TestBatchRoutesStayInsideTheCollection(t *testing.T) {
	db, _, mw := playOnly(t)
	s := streamer.NewForTesting()
	cache, err := streamer.NewMetadataCache(db)
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	s.SetMetadataCache(cache)
	for _, hash := range []string{collHeld, collOther} {
		if err := cache.Set(context.Background(), &streamer.TorrentInfo{InfoHash: hash, Name: "title " + hash[:1], TotalSize: 1,
			Files: []streamer.FileInfo{{Index: 0, Path: "x.mkv", Size: 1, IsVideo: true}}}); err != nil {
			t.Fatal(err)
		}
		_ = cache.SetArt(context.Background(), hash, &streamer.CachedArt{Source: "torrent", Path: "art.jpg"})
	}
	router := gin.New()
	router.POST("/api/stream/metadata/batch", mw, StreamMetadataBatch(s))
	router.POST("/api/stream/art/resolve/batch", mw, ResolveArtBatch(s, nil, nil, nil))

	for url, body := range map[string]string{
		"/api/stream/metadata/batch":    `{"hashes":["` + collHeld + `","` + collOther + `"]}`,
		"/api/stream/art/resolve/batch": `{"items":[{"hash":"` + collHeld + `","name":"a"},{"hash":"` + collOther + `","name":"b"}]}`,
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, batchReq(url, body))
		var resp struct {
			Results map[string]json.RawMessage `json:"results"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%s: status %d, %v, %s", url, w.Code, err, w.Body)
		}
		if _, ok := resp.Results[collHeld]; !ok || len(resp.Results) != 1 {
			t.Errorf("%s answered %v, want only the held torrent", url, resp.Results)
		}
		if strings.Contains(w.Header().Get("Cache-Control"), "public") {
			t.Errorf("%s: an answer that depends on the account must not be cached as public", url)
		}
	}

	// What the policy granted this request is what decides: an account that
	// may add torrents is not held to its collection.
	free := gin.New()
	free.POST("/api/stream/metadata/batch", mw, func(c *gin.Context) {
		c.Set("access.permissions", map[string]bool{access.Play: true, access.Stream: true})
	}, StreamMetadataBatch(s))
	w := httptest.NewRecorder()
	free.ServeHTTP(w, batchReq("/api/stream/metadata/batch", `{"hashes":["`+collHeld+`","`+collOther+`"]}`))
	var resp struct {
		Results map[string]json.RawMessage `json:"results"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || len(resp.Results) != 2 {
		t.Errorf("account that may add torrents got %v (%v), want both", resp.Results, err)
	}
}
