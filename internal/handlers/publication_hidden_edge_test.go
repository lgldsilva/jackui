package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// An edge has neither the primary's mounts nor its downloads: it cannot judge a
// folder hidden there, so the listings of whoever hides anything are relayed.
func TestPublicationListingsAreRelayedByAnEdge(t *testing.T) {
	pool := seededPool(t)
	fav, err := streamer.NewFavorites(pool)
	if err != nil {
		t.Fatal(err)
	}
	s := streamer.NewForTesting()
	s.SetFavorites(fav)
	curtain := PublicationCurtain{Hidden: ManagerHiddenCurtain(s, nil, nil), HidesAny: HidesAnything(s), Intents: &identitiesFake{},
		Relay: func(c *gin.Context) { c.String(http.StatusOK, "from-primary") }}
	r := gin.New()
	r.Use(middleware.RevealHidden())
	RegisterPublicationUser(r.Group("/api"), PublicationUserDeps{Publisher: &fakePublisher{}, Destinations: fakeGranted{}, Intents: &fakeOwnerIntents{},
		Packs: &fakePacks{}, Curtain: curtain, UserOf: func(*gin.Context) (int64, bool) { return 5, true }})
	check := func(what string, reveal, relayed bool) {
		t.Helper()
		for _, q := range []struct{ method, path, body string }{
			{"GET", "/api/publication/intents", ""}, {"GET", "/api/publication/packs", ""},
			{"GET", "/api/publication/packs/" + mgrHashA + "/intents?accountId=a&logicalId=l", ""},
			{"POST", "/api/publication/files/lookup", `{"infoHashes":["` + mgrHashA + `"]}`},
		} {
			req := httptest.NewRequest(q.method, q.path, strings.NewReader(q.body))
			if reveal {
				req.Header.Set("X-JackUI-Reveal-Hidden", "1")
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if body := w.Body.String(); w.Code != http.StatusOK || (body == "from-primary") != relayed {
				t.Errorf("%s: %s = %d %s, relayed should be %v", what, q.path, w.Code, body, relayed)
			}
		}
	}
	check("nothing hidden", false, false)
	if err := fav.SetLocalPathHidden(t.Context(), 5, "Primary only", "secret", true); err != nil {
		t.Fatal(err)
	}
	check("a folder on a mount this node lacks", false, true)
	check("revealed", true, false)
	_ = pool.Close()
	check("what is hidden cannot be read", false, true)
}
