package jackett

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// jackettWith serves two indexers, "fast" and "slow"; slow only ends with its
// request, like an indexer stuck behind a challenge.
func jackettWith(t *testing.T, fast http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/indexers/all/"):
			_, _ = fmt.Fprint(w, `<indexers><indexer id="slow" configured="true"><title>Slow</title></indexer><indexer id="fast" configured="true"><title>Fast</title></indexer></indexers>`)
		case strings.Contains(r.URL.Path, "/indexers/slow/"):
			<-r.Context().Done()
		default:
			fast(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, "test")
}

func TestCollectKeepsWhatTheFastIndexersFound(t *testing.T) {
	var category string
	client := jackettWith(t, func(w http.ResponseWriter, r *http.Request) {
		category = r.URL.Query().Get("Category[]")
		_, _ = fmt.Fprint(w, `{"Results":[{"Title":"Show S01E01"}]}`)
	})
	for name, limits := range map[string]Limits{
		"each":  {Each: 50 * time.Millisecond, Total: time.Minute},
		"total": {Each: time.Minute, Total: 300 * time.Millisecond},
	} {
		got, err := client.Collect(t.Context(), "Show", "5000", nil, limits)
		if err != nil || len(got) != 1 || category != "5000" {
			t.Fatalf("%s: got %v in category %q, err %v", name, got, category, err)
		}
	}
}

func TestCollectFailsWhenNoIndexerAnswers(t *testing.T) {
	client := jackettWith(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) })
	if got, err := client.Collect(t.Context(), "Show", "", nil, Limits{Each: 50 * time.Millisecond, Total: time.Second}); err == nil {
		t.Fatalf("got %v, want an error", got)
	}
}

func TestCollectAnswersEmptyWhenNothingWasFound(t *testing.T) {
	client := jackettWith(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, `{"Results":[]}`) })
	if got, err := client.Collect(t.Context(), "Show", "", nil, Limits{Each: 50 * time.Millisecond, Total: time.Second}); err != nil || len(got) != 0 {
		t.Fatalf("got %v, err %v", got, err)
	}
}

func TestCollectFailsWithoutIndexers(t *testing.T) {
	client := jackettWith(t, func(http.ResponseWriter, *http.Request) {})
	if got, err := client.Collect(t.Context(), "Show", "", []string{"gone"}, Limits{Each: time.Second, Total: time.Second}); err == nil {
		t.Fatalf("got %v, want an error", got)
	}
}

func TestCollectLimitsTheIndexerListToo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	t.Cleanup(srv.Close)
	start := time.Now()
	_, err := New(srv.URL, "test").Collect(t.Context(), "Show", "", nil, Limits{Each: time.Second, Total: 100 * time.Millisecond})
	if err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("err %v after %v", err, time.Since(start))
	}
}

// Jackett's "all" answers nothing when one source is stuck or misconfigured.
func TestSearchAllSurvivesABrokenSource(t *testing.T) {
	saved := searchAllLimits
	searchAllLimits = Limits{Each: 100 * time.Millisecond, Total: time.Second}
	defer func() { searchAllLimits = saved }()
	client := jackettWith(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"Results":[{"Title":"Show S01E01"}]}`)
	})
	for _, indexers := range [][]string{nil, {"all"}, {"slow", "fast"}} {
		got, err := client.SearchContext(t.Context(), "Show", "", indexers)
		if err != nil || len(got) != 1 {
			t.Fatalf("%v: got %v, %v", indexers, got, err)
		}
	}
}

func TestSearchAllAsksJackettItselfWithoutAList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/indexers/all/results") {
			_, _ = fmt.Fprint(w, `{"Results":[{"Title":"Show S01E01"}]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	if got, err := New(srv.URL, "test").Search("Show", "", nil); err != nil || len(got) != 1 {
		t.Fatalf("got %v, %v", got, err)
	}
}
