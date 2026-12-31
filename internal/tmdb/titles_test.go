package tmdb

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// duneIDs are TMDB's two "Duna": the fake answers by the year it was asked for,
// so a lookup that lost the year would return the 2021 one twice.
var duneIDs = map[string]int{"1984": 15121, "2021": 438631}

func TestTitlesSendsTheTitleAsTypedAndTheYear(t *testing.T) {
	for _, tc := range []struct {
		title  string
		year   int
		wantID int
	}{
		{"Duna", 1984, 15121},
		{"Duna", 2021, 438631},
		{"1917", 0, 1},
		{"Blade Runner 2049", 0, 2},
	} {
		var asked url.Values
		client := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
			asked = r.URL.Query()
			id := map[string]int{"1917": 1, "Blade Runner 2049": 2}[asked.Get("query")]
			if dune, ok := duneIDs[asked.Get("year")]; ok {
				id = dune
			}
			_, _ = fmt.Fprintf(w, `{"results":[{"id":%d,"title":%q,"release_date":"%04d-01-01","media_type":"movie"}]}`, id, asked.Get("query"), tc.year)
		})
		got, err := client.Titles(t.Context(), tc.title, tc.year, "")
		if err != nil || len(got) != 1 || got[0].TmdbID != tc.wantID || got[0].Year != tc.year {
			t.Fatalf("%q %d: got %+v, err %v", tc.title, tc.year, got, err)
		}
		wantYear := ""
		if tc.year > 0 {
			wantYear = strconv.Itoa(tc.year)
		}
		if asked.Get("query") != tc.title || asked.Get("year") != wantYear {
			t.Fatalf("%q %d: asked %v", tc.title, tc.year, asked)
		}
	}
}

func TestTitlesAsksTheMultiSearchWithTheUsualArguments(t *testing.T) {
	client := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/3/search/multi" || q.Get("api_key") != "testkey" || q.Get("include_adult") != "false" || q.Get("language") != "pt-BR" {
			t.Errorf("unexpected request %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		_, _ = io.WriteString(w, `{"results":[]}`)
	})
	if got, err := client.Titles(t.Context(), "x", 0, ""); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("nothing found must be an empty list, got %#v, err %v", got, err)
	}
}

func TestTitlesKeepsTheKindAndAtMostFive(t *testing.T) {
	page := `{"results":[
		{"id":1,"media_type":"movie","title":"A"},
		{"id":2,"media_type":"tv","name":"B","first_air_date":"2005-03-24"},
		{"id":3,"media_type":"person","name":"P"},
		{"id":4,"media_type":"tv","name":"C","original_name":"See","poster_path":"/c.jpg","overview":"o","vote_average":8.5},
		{"id":5,"media_type":"movie","title":"D"},
		{"id":6,"media_type":"movie","title":"E"},
		{"id":7,"media_type":"movie","title":"F"}]}`
	client := catalogClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, page) })
	all, err := client.Titles(t.Context(), "x", 0, "")
	if err != nil || len(all) != 5 || all[0].TmdbID != 1 || all[4].TmdbID != 6 {
		t.Fatalf("want five movie/tv entries best first, got %+v, err %v", all, err)
	}
	shows, err := client.Titles(t.Context(), "x", 0, "tv")
	want := []Match{
		{TmdbID: 2, Kind: "tv", Title: "B", Year: 2005},
		{TmdbID: 4, Kind: "tv", Title: "C", OriginalTitle: "See", PosterURL: imageBase + "/c.jpg", Overview: "o", VoteAverage: 8.5},
	}
	if err != nil || !reflect.DeepEqual(shows, want) {
		t.Fatalf("tv: got %+v, err %v", shows, err)
	}
}

func TestTitlesFailures(t *testing.T) {
	var none *Client
	for _, c := range []*Client{none, {}} {
		if _, err := c.Titles(t.Context(), "x", 0, ""); !errors.Is(err, ErrDisabled) {
			t.Fatalf("want ErrDisabled, got %v", err)
		}
	}
	down := catalogClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	if got, err := down.Titles(t.Context(), "x", 0, ""); err == nil || got != nil {
		t.Fatalf("an upstream failure must not read as an empty list: %+v %v", got, err)
	}
	gone := &Client{apiKey: "testkey", http: &http.Client{Transport: failingTransport{}}}
	_, err := gone.Titles(t.Context(), "Duna 1984", 0, "")
	if err == nil || strings.Contains(err.Error(), "Duna") || strings.Contains(err.Error(), "testkey") {
		t.Fatalf("neither the title nor the key may reach the error: %v", err)
	}
}

func TestImdbID(t *testing.T) {
	var asked string
	client := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Path + "?" + r.URL.RawQuery
		switch r.URL.Path {
		case "/3/movie/438631/external_ids":
			_, _ = io.WriteString(w, `{"imdb_id":"tt1160419","id":438631}`)
		case "/3/tv/1399/external_ids":
			_, _ = io.WriteString(w, `{"id":1399}`)
		case "/3/tv/1/external_ids":
			w.WriteHeader(http.StatusNotFound)
		case "/3/movie/2/external_ids":
			_, _ = io.WriteString(w, `not json`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	if got, err := client.ImdbID(t.Context(), "movie", 438631); err != nil || got != "tt1160419" {
		t.Fatalf("got %q, err %v", got, err)
	}
	if asked != "/3/movie/438631/external_ids?api_key=testkey" {
		t.Fatalf("asked %s", asked)
	}
	if got, err := client.ImdbID(t.Context(), "tv", 1399); err != nil || got != "" {
		t.Fatalf("no id must be an empty string without error, got %q, err %v", got, err)
	}
	for _, c := range []struct {
		kind string
		id   int
	}{{"tv", 1}, {"movie", 2}} {
		if got, err := client.ImdbID(t.Context(), c.kind, c.id); err == nil || got != "" {
			t.Fatalf("%s %d: an upstream failure is an error, got %q, %v", c.kind, c.id, got, err)
		}
	}
	if _, err := client.ImdbID(t.Context(), "film", 1); err == nil {
		t.Fatal("an unknown kind is an error")
	}
	var none *Client
	for _, c := range []*Client{none, {}} {
		if _, err := c.ImdbID(t.Context(), "movie", 1); !errors.Is(err, ErrDisabled) {
			t.Fatalf("want ErrDisabled, got %v", err)
		}
	}
}

// Match keeps its tolerant helper: any failure reads as "no id".
func TestFetchImdbIDStaysTolerant(t *testing.T) {
	client := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/3/movie/438631/external_ids" {
			_, _ = io.WriteString(w, `{"imdb_id":"tt1160419"}`)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	})
	if got := client.fetchImdbID(t.Context(), "movie", 438631); got != "tt1160419" {
		t.Fatalf("got %q", got)
	}
	for _, c := range []struct {
		kind string
		id   int
	}{{"tv", 1}, {"film", 1}} {
		if got := client.fetchImdbID(t.Context(), c.kind, c.id); got != "" {
			t.Fatalf("%s %d: got %q, want an empty id", c.kind, c.id, got)
		}
	}
}
