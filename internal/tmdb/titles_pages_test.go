package tmdb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestTitlesNeverCachesPartialPages(t *testing.T) {
	for _, kind := range []string{"tv", "movie", ""} {
		t.Run("kind="+kind, func(t *testing.T) {
			checkPartialPages(t, kind)
		})
	}
}

func checkPartialPages(t *testing.T, kind string) {
	t.Helper()
	var calls int
	c := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Get("page") != "2" {
			_, _ = io.WriteString(w, `{"total_pages":2,"results":[{"id":1,"name":"X","title":"X","media_type":"movie"}]}`)
			return
		}
		if calls == 2 {
			w.WriteHeader(http.StatusBadRequest) // non-retryable page failure
			return
		}
		_, _ = io.WriteString(w, `{"total_pages":2,"results":[{"id":2,"name":"X","title":"X","media_type":"movie"}]}`)
	})
	first, err := c.Titles(t.Context(), "X", 0, kind)
	if err != nil || len(first) != 1 || first[0].TmdbID != 1 {
		t.Fatalf("partial results: %+v, err %v", first, err)
	}
	for range 2 {
		got, err := c.Titles(t.Context(), "x", 0, kind)
		if err != nil || len(got) != 2 || got[1].TmdbID != 2 || calls != 4 {
			t.Fatalf("after recovery: %d requests, want 4 and both namesakes, got %+v, err %v", calls, got, err)
		}
	}
}

type titlesTransport func(*http.Request) (*http.Response, error)

func (f titlesTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func titlesResponse(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestTitlesCancellationOnSecondPage(t *testing.T) {
	for _, lateSuccess := range []bool{false, true} {
		t.Run(fmt.Sprintf("lateSuccess=%t", lateSuccess), func(t *testing.T) {
			checkCanceledPage(t, lateSuccess)
		})
	}
}

func checkCanceledPage(t *testing.T, lateSuccess bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var pages []string
	c, _ := New("testkey", "", nil)
	c.SetTransport(titlesTransport(func(r *http.Request) (*http.Response, error) {
		page := r.URL.Query().Get("page")
		pages = append(pages, page)
		if len(pages) == 2 {
			cancel()
			if !lateSuccess {
				return nil, r.Context().Err()
			}
		}
		return titlesResponse(200, fmt.Sprintf(`{"total_pages":2,"results":[{"id":%s,"name":"X"}]}`, page)), nil
	}))
	_, err := c.Titles(ctx, "X", 0, "tv")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("want cancellation, got %v", err)
	}
	got, err := c.Titles(t.Context(), "X", 0, "tv")
	if err != nil || len(got) != 2 || !slices.Equal(pages, []string{"1", "2", "1", "2"}) {
		t.Fatalf("after cancellation: pages %v, got %+v, err %v", pages, got, err)
	}
	if got, err := c.Titles(ctx, "X", 0, "tv"); got != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cache hit after cancellation: got %+v, err %v", got, err)
	}
}

func TestTitlesFailedThirdPageKeepsBothEarlierPages(t *testing.T) {
	var pages []string
	c, _ := New("testkey", "", nil)
	c.SetTransport(titlesTransport(func(r *http.Request) (*http.Response, error) {
		page := r.URL.Query().Get("page")
		pages = append(pages, page)
		if page == "3" {
			return titlesResponse(http.StatusNotFound, ""), nil
		}
		return titlesResponse(200, fmt.Sprintf(`{"total_pages":3,"results":[{"id":%s,"name":"X"}]}`, page)), nil
	}))
	for range 2 { // the second search proves that a partial answer is not cached
		got, err := c.Titles(t.Context(), "X", 0, "tv")
		if err != nil || len(got) != 2 || got[0].TmdbID != 1 || got[1].TmdbID != 2 {
			t.Fatalf("want the first two pages, got %+v, err %v", got, err)
		}
	}
	if want := []string{"1", "2", "3", "1", "2", "3"}; !slices.Equal(pages, want) {
		t.Fatalf("pages %v, want %v", pages, want)
	}
}

func TestTitlesReportsAnUnfinishedSearchWithoutCandidates(t *testing.T) {
	c, _ := New("testkey", "", nil)
	c.SetTransport(titlesTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Query().Get("page") == "2" {
			return titlesResponse(http.StatusNotFound, ""), nil
		}
		return titlesResponse(200, `{"total_pages":2,"results":[{"id":1,"name":"X","media_type":"person"}]}`), nil
	}))
	if got, err := c.Titles(t.Context(), "X", 0, ""); err == nil {
		t.Fatalf("an unfinished search looks like one with no results: %+v", got)
	}
}

func TestTitlesCallerCancelsDuringExtraPage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		started := time.Now()
		c, _ := New("testkey", "", nil)
		c.SetTransport(titlesTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Query().Get("page") != "2" {
				return titlesResponse(200, `{"total_pages":2,"results":[{"id":1,"name":"X"}]}`), nil
			}
			cancel()
			<-r.Context().Done()
			return nil, r.Context().Err()
		}))
		if got, err := c.Titles(ctx, "X", 0, "tv"); got != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("got %+v, want cancellation, err %v", got, err)
		}
		if waited := time.Since(started); waited != 0 {
			t.Fatalf("the page ended by its own limit after %v, not by the caller", waited)
		}
	})
}

func TestTitlesRetriesTVWithinOneBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		deadline, _ := ctx.Deadline()
		var pages []string
		c, _ := New("testkey", "", nil)
		c.SetTransport(titlesTransport(func(r *http.Request) (*http.Response, error) {
			page := r.URL.Query().Get("page")
			checkTitleDeadline(t, r, deadline)
			pages = append(pages, page)
			if len(pages) == 1 {
				return titlesResponse(503, ""), nil
			}
			return titlesResponse(200, fmt.Sprintf(`{"total_pages":2,"results":[{"id":%s,"name":"X"}]}`, page)), nil
		}))
		got, err := c.Titles(ctx, "X", 0, "tv")
		if err != nil || len(got) != 2 || !slices.Equal(pages, []string{"1", "1", "2"}) {
			t.Fatalf("503 then success: pages %v, got %+v, err %v", pages, got, err)
		}
	})
}

func checkTitleDeadline(t *testing.T, r *http.Request, want time.Time) {
	t.Helper()
	page := r.URL.Query().Get("page")
	if page == "2" {
		want = time.Now().Add(time.Second)
	}
	if d, ok := r.Context().Deadline(); !ok || !d.Equal(want) {
		t.Errorf("page %s deadline %v, want %v", page, d, want)
	}
}

func TestTitlesTVBackoffLeavesTimeForResults(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		c, _ := New("testkey", "", nil)
		calls := 0
		c.SetTransport(titlesTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				time.Sleep(7 * time.Second)
				return titlesResponse(200, `{"total_pages":2,"results":[{"id":1,"name":"X"}]}`), nil
			}
			resp := titlesResponse(503, "")
			resp.Header.Set("Retry-After", "5")
			return resp, nil
		}))
		start := time.Now()
		got, err := c.Titles(ctx, "X", 0, "tv")
		if err != nil || len(got) != 1 || got[0].TmdbID != 1 || calls != 2 || time.Since(start) != 7750*time.Millisecond {
			t.Fatalf("elapsed %v, calls %d, got %+v, err %v", time.Since(start), calls, got, err)
		}
		if _, ok := c.titlesCache.get(titlesCacheKey("X", 0, "tv")); ok {
			t.Error("cached incomplete results")
		}
	})
}

func TestTitlesKeepsPagingUntilFiveMatchTheYear(t *testing.T) {
	for _, kind := range []string{"movie", "", "tv"} {
		t.Run("kind="+kind, func(t *testing.T) {
			checkTitleYear(t, kind)
		})
	}
}

func checkTitleYear(t *testing.T, kind string) {
	t.Helper()
	wantYear := "1985"
	if kind == "tv" {
		wantYear = ""
	}
	calls := 0
	c := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if y := r.URL.Query().Get("year"); y != wantYear {
			t.Errorf("query year %q, want %q", y, wantYear)
		}
		year := 1983 + calls
		var results []string
		for i := range 5 {
			results = append(results, fmt.Sprintf(`{"id":%d,"media_type":"movie","title":"X","name":"X",
				"release_date":"%d-01-01","first_air_date":"%d-01-01"}`, calls*10+i, year, year))
		}
		_, _ = fmt.Fprintf(w, `{"total_pages":3,"results":[%s]}`, strings.Join(results, ","))
	})
	got, err := c.Titles(t.Context(), "X", 1985, kind)
	if err != nil || calls != 2 || len(got) != 5 || got[4].Year != 1985 {
		t.Fatalf("calls %d, want 2 and five matches from 1985, got %+v, err %v", calls, got, err)
	}
}

func TestTitlesPagesOnlyUntilFiveDistinctExactMatches(t *testing.T) {
	const four = `{"id":1,"media_type":"movie","title":"X"},
		{"id":2,"media_type":"movie","title":" X "},
		{"id":3,"media_type":"movie","title":"x"},
		{"id":4,"media_type":"movie","title":"Y","original_title":"x"}`
	const fifth = `{"id":5,"media_type":"movie","title":"X"}`
	const other = `{"id":9,"media_type":"movie","title":"X II"}`
	for _, kind := range []string{"movie", ""} {
		for _, tc := range []struct {
			name    string
			results []string
			lastID  int
		}{
			{"enough", []string{four + "," + fifth}, 5},
			{"second", []string{four + "," + other + `,{"id":1,"media_type":"movie","title":"X"}`, fifth}, 5},
			{"cap", []string{four + "," + other, other, other}, 9},
		} {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				c, calls := pagedTitlesClient(t, kind, tc.results)
				got, err := c.Titles(t.Context(), "X", 0, kind)
				if err != nil || len(got) != 5 || got[4].TmdbID != tc.lastID || *calls != len(tc.results) {
					t.Fatalf("calls %d, want %d, last id want %d, got %+v, err %v", *calls, len(tc.results), tc.lastID, got, err)
				}
			})
		}
	}
}

func pagedTitlesClient(t *testing.T, kind string, results []string) (*Client, *int) {
	t.Helper()
	path := "/3/search/multi"
	if kind == "movie" {
		path = "/3/search/movie"
	}
	calls := 0
	c := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		q := r.URL.Query()
		page := ""
		if calls > 1 {
			page = fmt.Sprint(calls)
		}
		if r.URL.Path != path || q.Get("page") != page || q.Get("query") != "X" || q.Get("year") != "" || calls > len(results) {
			t.Errorf("unexpected request #%d: %s", calls, r.URL.RequestURI())
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = fmt.Fprintf(w, `{"total_pages":40,"results":[%s]}`, results[calls-1])
	})
	return c, &calls
}

func TestTitlesMultiCountsKindsSeparatelyAndSkipsPeople(t *testing.T) {
	c, calls := pagedTitlesClient(t, "", []string{
		`{"id":1,"media_type":"movie","title":"X"},{"id":2,"media_type":"movie","title":"X"},
		 {"id":3,"media_type":"movie","title":"X"},{"id":4,"media_type":"movie","title":"X"},
		 {"id":5,"media_type":"person","name":"X"}`,
		`{"id":1,"media_type":"tv","name":"Y","original_name":"X"}`,
	})
	got, err := c.Titles(t.Context(), "X", 0, "")
	if err != nil || *calls != 2 || len(got) != 5 || got[4].Kind != "tv" || got[4].TmdbID != 1 {
		t.Fatalf("calls %d, got %+v, err %v", *calls, got, err)
	}
}
