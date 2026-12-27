package handlers

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/seedgoal"
)

func TestGoalHiddenDetached(t *testing.T) {
	f := newDLHiddenFixture(t)
	db := dbtest.NewDB(t)
	if _, err := db.Exec("INSERT INTO seed_goals(user_id,info_hash,selected,removed_at) VALUES($1,repeat('a',40),'{0}',now()),($2,repeat('b',40),'{0}',now())", f.alice, f.bob); err != nil {
		t.Fatal(err)
	}
	if err := f.fav.SetLocalPathHidden(t.Context(), f.alice, "Movies", "private", true); err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("auth.claims", &auth.Claims{UserID: f.alice, Role: auth.RoleUser}) }, middleware.RevealHidden())
	r.GET("/", SeedGoals(&seedgoal.Watch{DB: db}, f.s, f.browser, f.authSt))
	for _, reveal := range []bool{false, true} {
		req := httptest.NewRequest("GET", "/", nil)
		if reveal {
			req.Header.Set("X-JackUI-Reveal-Hidden", "1")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != 200 || !reveal && w.Body.String() != "[]" || reveal && (!strings.Contains(w.Body.String(), strings.Repeat("a", 40)) || strings.Contains(w.Body.String(), strings.Repeat("b", 40))) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}
