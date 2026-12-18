package handlers

import (
	"context"
	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/library"
	"github.com/lgldsilva/jackui/internal/streamer"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTrackerScopeLibrary(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, db, 1, 2)
	lib, err := library.New(db)
	if err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("a", 40)
	_, err = lib.Upsert(context.Background(), library.UpsertInput{UserID: 1, InfoHash: hash, Magnet: "magnet:?xt=urn:btih:" + hash, Name: "public"})
	if err != nil {
		t.Fatal(err)
	}
	check := func(uid, want int) {
		r := gin.New()
		r.GET("/:hash", func(c *gin.Context) { auth.SetClaims(c, &auth.Claims{UserID: uid, Role: auth.RoleUser}) }, StreamTrackers(streamer.NewForTesting(), lib))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/"+hash, nil))
		if w.Code != want || (want == 200 && w.Body.String() != "[]") {
			t.Fatalf("got %d %s", w.Code, w.Body.String())
		}
	}
	check(1, 200)
	check(2, 200)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	check(1, 500)
}
