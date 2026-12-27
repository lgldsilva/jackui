package handlers

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/tmdb"
)

func TestTmdbEpisodes(t *testing.T) {
	const route = "/tv/:id/episodes"
	h := TmdbEpisodes(func(ctx context.Context, id int) (*tmdb.Series, error) {
		if id != 42 || ctx.Err() != nil {
			t.Fatalf("unexpected call %d", id)
		}
		return &tmdb.Series{ID: id, Title: "Title", OriginalTitle: "Original", Episodes: []tmdb.Episode{}}, nil
	})
	for _, id := range []string{"0", "-1", "1.3", "2147483648", "x", "+42"} {
		if got := hgHGET(t, route, h, "/tv/"+id+"/episodes"); got.Code != http.StatusBadRequest {
			t.Fatalf("id %s, got %d", id, got.Code)
		}
	}
	const valid = "/tv/42/episodes"
	got := hgHGET(t, route, h, valid)
	if got.Code != http.StatusOK || got.Body.String() != `{"id":42,"title":"Title","originalTitle":"Original","episodes":[]}` {
		t.Fatalf("unexpected reply %d %s", got.Code, got.Body)
	}
	var disabled *tmdb.Client
	if w := hgHGET(t, route, TmdbEpisodes(disabled.ReleasedEpisodes), valid); w.Code != http.StatusServiceUnavailable {
		t.Fatal(w.Code)
	}
	failed := TmdbEpisodes(func(context.Context, int) (*tmdb.Series, error) { return nil, errors.New("upstream details") })
	if w := hgHGET(t, route, failed, valid); w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), "upstream details") {
		t.Fatalf("unexpected failure response %d %s", w.Code, w.Body)
	}
}
