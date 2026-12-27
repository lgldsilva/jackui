package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/tmdb"
)

func TestTmdbSearchSeries(t *testing.T) {
	const route = "/search/tv"
	var asked string
	h := TmdbSearchSeries(func(_ context.Context, name string) ([]tmdb.Match, error) {
		asked = name
		return []tmdb.Match{{TmdbID: 7, Kind: "tv", Title: "Lost"}}, nil
	})
	longest := strings.Repeat("é", maxSeriesQuery)
	for _, bad := range []string{"", "   ", longest + "é"} {
		if w := hgHGET(t, route, h, route+"?q="+url.QueryEscape(bad)); w.Code != http.StatusBadRequest || asked != "" {
			t.Fatalf("%q: got %d, asked %q", bad, w.Code, asked)
		}
	}
	if w := hgHGET(t, route, h, route+"?q=+lost+"); w.Code != http.StatusOK || asked != "lost" || !strings.Contains(w.Body.String(), `"tmdbId":7`) {
		t.Fatalf("got %d %s, asked %q", w.Code, w.Body, asked)
	}
	if w := hgHGET(t, route, h, route+"?q="+url.QueryEscape(longest)); w.Code != http.StatusOK {
		t.Fatalf("the longest name got %d", w.Code)
	}
	var disabled *tmdb.Client
	if w := hgHGET(t, route, TmdbSearchSeries(disabled.SearchSeries), route+"?q=x"); w.Code != http.StatusServiceUnavailable {
		t.Fatal(w.Code)
	}
	failed := TmdbSearchSeries(func(context.Context, string) ([]tmdb.Match, error) { return nil, errors.New("upstream details") })
	if w := hgHGET(t, route, failed, route+"?q=x"); w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), "upstream details") {
		t.Fatalf("unexpected failure response %d %s", w.Code, w.Body)
	}
}
