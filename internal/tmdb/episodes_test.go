package tmdb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const seriesPath = "/3/tv/42"
const details = `{"id":42,"name":"Série","original_name":"Show","first_air_date":"1997-05-01","seasons":[{"season_number":3},{"season_number":0},{"season_number":1,"episode_count":5}]}`

func catalogClient(t *testing.T, fn http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(fn)
	t.Cleanup(server.Close)
	return &Client{apiKey: "testkey", http: &http.Client{Transport: &testTransport{serverURL: server.URL}}}
}

func TestReleasedEpisodesUsesListedSeasonsAndOrdersAiredEpisodes(t *testing.T) {
	var calls atomic.Int32
	today := time.Now().Format(time.DateOnly)
	client := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("language") != "pt-BR" || r.URL.Query().Get("api_key") != "testkey" {
			t.Error("missing query arguments")
		}
		switch r.URL.Path {
		case seriesPath:
			_, _ = io.WriteString(w, details)
		case seriesPath + "/season/3":
			_, _ = io.WriteString(w, `{"season_number":3,"episodes":[{"episode_number":1,"air_date":"2004-02-29","name":"Three"}]}`)
		case seriesPath + "/season/1":
			_, _ = fmt.Fprintf(w, `{"season_number":1,"episodes":[{"episode_number":2,"name":"Two","air_date":"%s"},{"episode_number":1,"name":"One","air_date":"2002-05-05"},{"episode_number":3,"air_date":null},{"episode_number":4,"air_date":"9999-01-01"},{"episode_number":5,"air_date":"2001-02-29"}]}`, today)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	})
	got, err := client.ReleasedEpisodes(t.Context(), 42)
	want := &Series{ID: 42, Title: "Série", OriginalTitle: "Show", Year: 1997, Episodes: []Episode{
		{Season: 1, Episode: 1, Name: "One", AirDate: "2002-05-05"},
		{Season: 1, Episode: 2, Name: "Two", AirDate: today},
		{Season: 3, Episode: 1, Name: "Three", AirDate: "2004-02-29"},
	}}
	if err != nil || !reflect.DeepEqual(got, want) || calls.Load() != 3 {
		t.Fatalf("got %+v, err %v, calls %d", got, err, calls.Load())
	}
}

func TestReleasedEpisodesEmpty(t *testing.T) {
	client := catalogClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"id":42,"name":"No episodes","seasons":[]}`)
	})
	got, err := client.ReleasedEpisodes(t.Context(), 42)
	if err != nil || got.Episodes == nil || len(got.Episodes) != 0 {
		t.Fatalf("got %+v, err %v", got, err)
	}
}

func TestReleasedEpisodesFailsClosed(t *testing.T) {
	for _, tc := range []struct{ show, season string }{
		{"", ""}, {"bad", ""}, {"{}", ""}, {`{"id":42,"name":"X","seasons":[{},{}]}`, ""},
		{`{"id":42,"name":"X","seasons":[{"season_number":1},{"season_number":1}]}`, ""},
		{details, ""}, {details, "bad"}, {details, `{"season_number":1,"episodes":[]}`},
		{details, `{"season_number":2,"episodes":[]}`},
	} {
		client := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
			body := tc.show
			if r.URL.Path != seriesPath {
				body = tc.season
			}
			if body == "" {
				w.WriteHeader(503)
				body = "testkey"
			}
			_, _ = io.WriteString(w, body)
		})
		got, err := client.ReleasedEpisodes(t.Context(), 42)
		if err == nil || got != nil || strings.Contains(err.Error(), "testkey") {
			t.Errorf("invalid response %+v accepted or leaked: got %+v %v", tc, got, err)
		}
	}
}

func TestReleasedEpisodesValidation(t *testing.T) {
	c := &Client{}
	if _, err := c.ReleasedEpisodes(t.Context(), 42); !errors.Is(err, ErrDisabled) {
		t.Fatal(err)
	}
	c.apiKey = "testkey"
	if _, err := c.ReleasedEpisodes(t.Context(), -1); err == nil {
		t.Fatal("invalid id accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c.http = &http.Client{}
	if _, err := c.ReleasedEpisodes(ctx, 42); !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "testkey") {
		t.Fatal(err)
	}
}

func TestRegularSeasonsBound(t *testing.T) {
	refs := make([]seasonRef, maxCatalogSeasons+1)
	for i := range refs {
		n := i + 1
		refs[i].Number = &n
	}
	if _, err := regularSeasons(refs); !errors.Is(err, errIncompleteCatalog) {
		t.Fatalf("missing listing limit: %v", err)
	}
	if _, err := regularSeasons(refs[:maxCatalogSeasons]); err != nil {
		t.Fatal(err)
	}
}

func TestMalformedSeasonCannotContaminateCatalog(t *testing.T) {
	const show = `{"id":42,"name":"Show","seasons":[{"season_number":2}]}`
	for _, episodes := range []string{
		`[{"episode_number":1,"air_date":"2010-03-03","season_number":4}]`,
		`[{"episode_number":1},{"episode_number":1}]`,
		`[{"episode_number":0}]`,
		`null`,
	} {
		client := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == seriesPath {
				_, _ = io.WriteString(w, show)
				return
			}
			_, _ = fmt.Fprintf(w, `{"season_number":2,"episodes":%s}`, episodes)
		})
		if got, err := client.ReleasedEpisodes(t.Context(), 42); !errors.Is(err, errIncompleteCatalog) || got != nil {
			t.Errorf("invalid listing %s produced %+v %v", episodes, got, err)
		}
	}
}

func TestCatalogCancellationStopsBeforeScheduling(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var c Client
	if got, err := c.episodesBySeason(ctx, "/tv/42", []seasonRef{{}}, "2025-04-08"); got != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled catalog returned %v, %v", got, err)
	}
}

func FuzzReleasedByCalendarDay(f *testing.F) {
	f.Add(int16(0))
	f.Add(int16(-1))
	f.Add(int16(1))
	f.Fuzz(func(t *testing.T, offset int16) {
		cutoff := time.Date(2024, 2, 29, 13, 14, 0, 0, time.FixedZone("local", -3*60*60))
		date := cutoff.AddDate(0, 0, int(offset)).Format(time.DateOnly)
		if releasedBy(date, cutoff.Format(time.DateOnly)) != (offset <= 0) {
			t.Fatalf("wrong release classification on %s", date)
		}
	})
}
