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
	"sync"
	"sync/atomic"
	"testing"
	"time"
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
	tvPage := `{"results":[
		{"id":2,"name":"B","first_air_date":"2005-03-24"},
		{"id":4,"name":"C","original_name":"See","poster_path":"/c.jpg","overview":"o","vote_average":8.5}]}`
	client := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/3/search/tv" {
			_, _ = io.WriteString(w, tvPage)
			return
		}
		_, _ = io.WriteString(w, page)
	})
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

func TestTitlesUsesSearchSeriesForTVAndKeepsNamesakesPastFirstFive(t *testing.T) {
	var paths []string
	client := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path != "/3/search/tv" {
			t.Errorf("tv lookup used %s, want /3/search/tv", r.URL.Path)
		}
		if r.URL.Query().Get("page") == "2" {
			_, _ = io.WriteString(w, `{"total_pages":2,"results":[
				{"id":200,"name":"The Office UK","original_name":"The Office","first_air_date":"2001-07-09"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"total_pages":2,"results":[
			{"id":1,"name":"The Office: Spin 1","first_air_date":"2020-01-01"},
			{"id":2,"name":"The Office: Spin 2","first_air_date":"2021-01-01"},
			{"id":3,"name":"The Office: Spin 3","first_air_date":"2022-01-01"},
			{"id":4,"name":"The Office: Spin 4","first_air_date":"2023-01-01"},
			{"id":5,"name":"The Office: Spin 5","first_air_date":"2024-01-01"},
			{"id":100,"name":"A Repartição","original_name":"The Office","first_air_date":"2005-03-24"}]}`)
	})
	got, err := client.Titles(t.Context(), "The Office", 0, "tv")
	if err != nil || len(got) != 5 {
		t.Fatalf("got %+v, err %v", got, err)
	}
	if got[0].TmdbID != 100 || got[1].TmdbID != 200 || got[0].Kind != "tv" || got[1].Kind != "tv" {
		t.Fatalf("both exact namesakes must lead the five results: %+v", got)
	}
	if len(paths) != 2 {
		t.Fatalf("expected SearchSeries to read both pages, got paths %v", paths)
	}

	byYear, err := client.Titles(t.Context(), "The Office", 2001, "tv")
	if err != nil || len(byYear) < 2 || byYear[0].TmdbID != 200 {
		t.Fatalf("the asked year must come first: got %+v, err %v", byYear, err)
	}
}

func TestTitlesUsesSearchMovieWithYearAndRanksExactMatchesFirst(t *testing.T) {
	var asked url.Values
	var path string
	client := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		asked = r.URL.Query()
		_, _ = io.WriteString(w, `{"results":[
			{"id":1,"title":"Duna: Parte Dois","release_date":"2024-01-01"},
			{"id":2,"title":"O Mundo de Duna","release_date":"1984-01-01"},
			{"id":3,"title":"Duna: Extras","release_date":"1984-01-01"},
			{"id":4,"title":"Duna: Making Of","release_date":"1984-01-01"},
			{"id":5,"title":"Duna: Crônicas","release_date":"1984-01-01"},
			{"id":15121,"title":"Duna","original_title":"Dune","release_date":"1984-12-14"}]}`)
	})
	got, err := client.Titles(t.Context(), "Duna", 1984, "movie")
	if err != nil || len(got) != 5 {
		t.Fatalf("got %+v, err %v", got, err)
	}
	if path != "/3/search/movie" || asked.Get("query") != "Duna" || asked.Get("year") != "1984" {
		t.Fatalf("unexpected request %s?%v", path, asked)
	}
	if got[0].TmdbID != 15121 || got[0].Kind != "movie" || got[0].Year != 1984 {
		t.Fatalf("exact movie namesake past index 4 must lead: %+v", got)
	}
}

func TestTitlesCachesForTenMinutesWithoutErrorsAndIsRaceSafe(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Bool
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	client := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if fail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = fmt.Fprintf(w, `{"results":[{"id":438631,"title":%q,"release_date":"2021-10-21","media_type":"movie"}]}`, r.URL.Query().Get("query"))
	})
	client.titlesCache.now = func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}

	// Failed lookups must never be cached (httpretry may retry the 500).
	fail.Store(true)
	if _, err := client.Titles(t.Context(), "Duna", 2021, ""); err == nil {
		t.Fatal("expected error")
	}
	afterFail := calls.Load()
	fail.Store(false)
	first, err := client.Titles(t.Context(), "Duna", 2021, "")
	if err != nil || len(first) != 1 || calls.Load() != afterFail+1 {
		t.Fatalf("error was cached or lookup failed: calls=%d (afterFail=%d), got=%+v, err=%v", calls.Load(), afterFail, first, err)
	}

	// Mutating the caller's slice must not poison the cache.
	first[0].Title = "mutated"

	// Normalized repeat hits the cache concurrently without races.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := client.Titles(t.Context(), "  duna  ", 2021, "")
			if err != nil || len(got) != 1 || got[0].Title != "Duna" {
				t.Errorf("concurrent cached read got %+v, err %v", got, err)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != afterFail+1 {
		t.Fatalf("repeat lookup hit TMDB: calls=%d, want %d", calls.Load(), afterFail+1)
	}

	// Different year or kind misses the cache.
	if _, err := client.Titles(t.Context(), "Duna", 1984, ""); err != nil || calls.Load() != afterFail+2 {
		t.Fatalf("different year should miss cache: calls=%d, want %d, err=%v", calls.Load(), afterFail+2, err)
	}

	// After 10 minutes the entry expires.
	nowMu.Lock()
	now = now.Add(10 * time.Minute)
	nowMu.Unlock()
	if _, err := client.Titles(t.Context(), "Duna", 2021, ""); err != nil || calls.Load() != afterFail+3 {
		t.Fatalf("expired entry should hit TMDB again: calls=%d, want %d, err=%v", calls.Load(), afterFail+3, err)
	}
}

func TestTitlesCacheCapsAt256Entries(t *testing.T) {
	var calls atomic.Int32
	client := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = fmt.Fprintf(w, `{"results":[{"id":%d,"title":%q,"media_type":"movie"}]}`, calls.Load(), r.URL.Query().Get("query"))
	})
	for i := range 256 {
		if _, err := client.Titles(t.Context(), fmt.Sprintf("t%d", i), 0, ""); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}
	// Adding the 257th entry evicts the oldest ("t0").
	if _, err := client.Titles(t.Context(), "t256", 0, ""); err != nil {
		t.Fatalf("insert 256: %v", err)
	}
	if calls.Load() != 257 {
		t.Fatalf("calls=%d, want 257", calls.Load())
	}
	// "t1" is still cached; "t0" was evicted.
	if _, err := client.Titles(t.Context(), "t1", 0, ""); err != nil || calls.Load() != 257 {
		t.Fatalf("t1 should still be cached: calls=%d, err=%v", calls.Load(), err)
	}
	if _, err := client.Titles(t.Context(), "t0", 0, ""); err != nil || calls.Load() != 258 {
		t.Fatalf("t0 should have been evicted: calls=%d, err=%v", calls.Load(), err)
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

func TestTitlesOrdersSeriesByYearWithoutDroppingAny(t *testing.T) {
	client := catalogClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"total_pages":1,"results":[
			{"id":1,"name":"Ruptura Total","first_air_date":"2025-01-01"},
			{"id":2,"name":"Ruptura","first_air_date":"2010-01-01"},
			{"id":3,"name":"Ruptura","first_air_date":"2022-02-18"}]}`)
	})
	// 2025 is the year of a season: the series must still be offered.
	for year, want := range map[int][]int{0: {2, 3, 1}, 2022: {3, 2, 1}, 2025: {2, 3, 1}} {
		found, err := client.Titles(t.Context(), "Ruptura", year, "tv")
		if err != nil {
			t.Fatal(err)
		}
		got := []int{}
		for _, m := range found {
			got = append(got, m.TmdbID)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("year %d: got %v, want %v", year, got, want)
		}
	}
}
