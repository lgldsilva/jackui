package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/watchfolder/held"
)

type fakeHeld struct {
	items          []held.Item
	err            error
	started, gone  []int64
	listedFor, who int
}

func (f *fakeHeld) HeldItems(_ context.Context, owner int) ([]held.Item, error) {
	f.listedFor = owner
	return f.items, f.err
}
func (f *fakeHeld) Start(_ context.Context, id int64, owner int) error {
	f.who = owner
	if f.err != nil {
		return f.err
	}
	f.started = append(f.started, id)
	return nil
}
func (f *fakeHeld) Discard(_ context.Context, id int64, owner int) error {
	f.who = owner
	if f.err != nil {
		return f.err
	}
	f.gone = append(f.gone, id)
	return nil
}

func TestWatchHeldRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	claims := &auth.Claims{UserID: 7, Username: "u"}
	id := gin.Params{{Key: "id", Value: "42"}}
	f := &fakeHeld{items: []held.Item{{ID: 42, Name: "a.torrent", Hold: held.Review}}}

	w := invokeCoverageHandlerWithClaims(t, WatchHeldList(f), http.MethodGet, "/api/watch/held", "", nil, claims)
	var got struct{ Items []held.Item }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Items) != 1 || f.listedFor != 7 {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	w = invokeCoverageHandlerWithClaims(t, WatchHeldStart(f), http.MethodPost, "/api/watch/held/42/start", "", id, claims)
	if w.Code != http.StatusAccepted || len(f.started) != 1 || f.started[0] != 42 || f.who != 7 {
		t.Fatalf("start: %d", w.Code)
	}
	w = invokeCoverageHandlerWithClaims(t, WatchHeldDiscard(f), http.MethodDelete, "/api/watch/held/42", "", id, claims)
	if w.Code != http.StatusNoContent || len(f.gone) != 1 {
		t.Fatalf("discard: %d", w.Code)
	}
}

func TestWatchHeldErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	claims := &auth.Claims{UserID: 7}
	id := gin.Params{{Key: "id", Value: "42"}}
	for name, c := range map[string]struct {
		h      gin.HandlerFunc
		params gin.Params
		claims *auth.Claims
		want   int
	}{
		"no user":      {WatchHeldStart(&fakeHeld{}), id, nil, http.StatusUnauthorized},
		"list no user": {WatchHeldList(&fakeHeld{}), nil, nil, http.StatusUnauthorized},
		"bad id":       {WatchHeldStart(&fakeHeld{}), gin.Params{{Key: "id", Value: "x"}}, claims, http.StatusBadRequest},
		"not held":     {WatchHeldStart(&fakeHeld{err: held.ErrNotFound}), id, claims, http.StatusNotFound},
		"discard gone": {WatchHeldDiscard(&fakeHeld{err: held.ErrNotFound}), id, claims, http.StatusNotFound},
		"store down":   {WatchHeldDiscard(&fakeHeld{err: errors.New("db")}), id, claims, http.StatusInternalServerError},
		"list down":    {WatchHeldList(&fakeHeld{err: errors.New("db")}), nil, claims, http.StatusInternalServerError},
	} {
		w := invokeCoverageHandlerWithClaims(t, c.h, http.MethodPost, "/x", "", c.params, c.claims)
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d", name, w.Code, c.want)
		}
	}
}
