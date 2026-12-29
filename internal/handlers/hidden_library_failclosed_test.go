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
	for _, path := range []string{"/library", "/library/hash/" + hashSecret, "/active", "/trackers/" + hashSecret, "/recommendations"} {
		if code, body := call(t, r, http.MethodGet, path, ""); code != http.StatusServiceUnavailable || !strings.Contains(body, errCurtainUnavailable.Error()) {
			t.Errorf("GET %s = %d %s, want 503 for the curtain", path, code, body)
		}
	}
	// The local paths alone cannot be read either.
	if _, err := dropHiddenLocalLibrary(cancelledGinCtx(uid), s, []library.Entry{*entry}, uid); err == nil {
		t.Error("the hidden local paths could not be read, and nothing said so")
	}
}
