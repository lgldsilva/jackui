package tmdb

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestSearchSeriesKeepsOrderAndShowsWithoutPoster(t *testing.T) {
	client := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/3/search/tv" || q.Get("query") != "the office & co" || q.Get("include_adult") != "false" ||
			q.Get("language") != "pt-BR" || q.Get("api_key") != "testkey" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"results":[
			{"id":7,"name":"A Repartição","original_name":"The Office","first_air_date":"2005-03-24","poster_path":"/p.jpg","overview":"Papel"},
			{"id":8,"name":"The Office UK","original_name":"The Office"},
			{"id":7,"name":"A Repartição","original_name":"The Office"}]}`)
	})
	got, err := client.SearchSeries(t.Context(), "the office & co")
	want := []Match{
		{TmdbID: 7, Kind: "tv", Title: "A Repartição", OriginalTitle: "The Office", Year: 2005, PosterURL: imageBase + "/p.jpg", Overview: "Papel"},
		{TmdbID: 8, Kind: "tv", Title: "The Office UK", OriginalTitle: "The Office"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, err %v", got, err)
	}
}

func TestSearchSeriesNothingFoundIsAnEmptyList(t *testing.T) {
	client := catalogClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"results":[]}`) })
	if got, err := client.SearchSeries(t.Context(), "zzz"); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("got %#v, err %v", got, err)
	}
}

func TestSearchSeriesReadsAFewPages(t *testing.T) {
	for total, want := range map[int]int{0: 1, 1: 1, 2: 2, 3: 3, 40: maxSeriesPages} {
		var pages []string
		client := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
			p := r.URL.Query().Get("page")
			pages = append(pages, p)
			_, _ = fmt.Fprintf(w, `{"total_pages":%d,"results":[{"id":%s,"name":"X"}]}`, total, p)
		})
		got, err := client.SearchSeries(t.Context(), "x")
		if err != nil || len(got) != want || len(pages) != want || got[want-1].TmdbID != want {
			t.Fatalf("%d pages: got %+v from %v, err %v", total, got, pages, err)
		}
	}
}

func TestSearchSeriesKeepsWhatItFoundWhenALaterPageFails(t *testing.T) {
	client := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") != "1" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, `{"total_pages":3,"results":[{"id":1,"name":"X"}]}`)
	})
	if got, err := client.SearchSeries(t.Context(), "x"); err != nil || len(got) != 1 {
		t.Fatalf("got %+v, err %v", got, err)
	}
}

func TestSearchSeriesFailures(t *testing.T) {
	var none *Client
	for _, c := range []*Client{none, {}} {
		if _, err := c.SearchSeries(t.Context(), "x"); !errors.Is(err, ErrDisabled) {
			t.Fatalf("want ErrDisabled, got %v", err)
		}
	}
	down := catalogClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	if _, err := down.SearchSeries(t.Context(), "x"); err == nil {
		t.Fatal("an upstream failure must not read as an empty list")
	}
	gone := &Client{apiKey: "testkey", http: &http.Client{Transport: failingTransport{}}}
	if _, err := gone.SearchSeries(t.Context(), "x"); err == nil || strings.Contains(err.Error(), "testkey") {
		t.Fatalf("the key must not reach the error: %v", err)
	}
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("no route")
}
