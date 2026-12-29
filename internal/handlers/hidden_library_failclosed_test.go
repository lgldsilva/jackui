package handlers

import (
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/library"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/tmdb"
)

// Continue Watching, the active torrents, the tracker panel and the
// recommendations refuse too when the hidden items cannot be read.
func TestLibraryCurtainReadErrorFailsClosed(t *testing.T) {
	lib, s := hiddenIdentityEnv(t, hashSecret, hashSecret)
	const uid = 7
	pool := seededPool(t)
	broken, err := streamer.NewFavorites(pool)
	if err != nil {
		t.Fatal(err)
	}
	_ = pool.Close()
	s.SetFavorites(broken)

	entry, err := lib.GetByHashPublic(t.Context(), uid, hashSecret)
	if err != nil || entry == nil {
		t.Fatalf("no library row: %v", err)
	}
	r := gin.New()
	r.Use(middleware.RevealHidden(), func(c *gin.Context) {
		c.Set("auth.claims", &auth.Claims{UserID: uid, Username: "u", Role: auth.RoleUser})
	})
	r.GET("/library", LibraryList(lib, s))
	r.GET("/library/hash/:hash", LibraryGetByHash(lib, s))
	r.GET("/active", StreamActive(s, nil))
	r.GET("/trackers/:hash", StreamTrackers(s, lib))
	r.GET("/recommendations", Recommendations(lib, s, &tmdb.Client{}))
	for _, path := range []string{"/library", "/library/hash/" + hashSecret, "/trackers/" + hashSecret, "/recommendations"} {
		if code, body := call(t, r, http.MethodGet, path, ""); code != http.StatusServiceUnavailable || !strings.Contains(body, errCurtainUnavailable.Error()) {
			t.Errorf("GET %s = %d %s, want 503 for the curtain", path, code, body)
		}
	}
	// With nothing to hide, whether it could be told does not matter.
	r.GET("/none", func(c *gin.Context) {
		list, err := dropHiddenEntries(c, s, nil, uid, false)
		c.JSON(http.StatusOK, gin.H{"n": len(list), "ok": err == nil})
	})
	if code, body := call(t, r, http.MethodGet, "/none", ""); code != http.StatusOK || !strings.Contains(body, `"ok":true`) {
		t.Errorf("empty library = %d %s", code, body)
	}
	if code, body := call(t, r, http.MethodGet, "/active", ""); code != http.StatusOK || strings.TrimSpace(body) != "[]" {
		t.Errorf("no active torrent = %d %s, want an empty list", code, body)
	}
	c := cancelledGinCtx(uid)
	if _, err := visibleActive(c, s, []*streamer.TorrentInfo{{InfoHash: hashSecret}}, uid); err == nil {
		t.Error("an active torrent was shown although the hidden ones could not be read")
	}
	// The local paths concern local files only.
	if got, err := dropHiddenLocalLibrary(c, s, []library.Entry{*entry}, uid); err != nil || len(got) != 1 {
		t.Errorf("torrents alone: %d, %v", len(got), err)
	}
	if _, err := dropHiddenLocalLibrary(c, s, []library.Entry{*entry, {InfoHash: localLibHash("Movies", "a.mkv")}}, uid); err == nil {
		t.Error("the hidden local paths could not be read, and nothing said so")
	}
}
