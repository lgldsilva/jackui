package jackett

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSearchCacheHitAndTTL(t *testing.T) {
	var hits atomic.Int32
	srv := searchServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(jackettResponse{
			Results: []jackettResult{{Title: "Ubuntu ISO", Seeders: 10}},
		})
	}))
	defer srv.Close()

	client := New(srv.URL, "k")
	now := time.Now()
	client.searchCache.now = func() time.Time { return now }

	res1, err := client.SearchContext(context.Background(), "ubuntu", "", nil)
	if err != nil || len(res1) != 1 {
		t.Fatalf("first search failed: len=%d err=%v", len(res1), err)
	}
	// Mutating returned slice must not poison the cache.
	res1[0].Title = "mutated"

	res2, err := client.SearchContext(context.Background(), "ubuntu", "", nil)
	if err != nil || len(res2) != 1 {
		t.Fatalf("second search failed: len=%d err=%v", len(res2), err)
	}
	if res2[0].Title != "Ubuntu ISO" {
		t.Fatalf("cache was mutated: got %q", res2[0].Title)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 upstream call (cached), got %d", hits.Load())
	}

	// Advance past TTL -> must hit upstream again.
	now = now.Add(searchCacheTTL + time.Second)
	if _, err := client.SearchContext(context.Background(), "ubuntu", "", nil); err != nil {
		t.Fatalf("post-TTL search failed: %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected 2 upstream calls after TTL, got %d", hits.Load())
	}
}

func TestSearchCacheClearedOnSetEndpoint(t *testing.T) {
	var hits atomic.Int32
	srv := searchServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(jackettResponse{
			Results: []jackettResult{{Title: "Item", Seeders: 1}},
		})
	}))
	defer srv.Close()

	client := New(srv.URL, "k1")
	if _, err := client.Search("item", "", nil); err != nil {
		t.Fatalf("first search: %v", err)
	}
	client.SetEndpoint(srv.URL, "k2")
	if _, err := client.Search("item", "", nil); err != nil {
		t.Fatalf("second search: %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected cache cleared on SetEndpoint (2 hits), got %d", hits.Load())
	}
}

func TestSearchCacheSingleflightDeduplicatesConcurrent(t *testing.T) {
	var hits atomic.Int32
	gate := make(chan struct{})
	srv := searchServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		<-gate
		_ = json.NewEncoder(w).Encode(jackettResponse{
			Results: []jackettResult{{Title: "Concurrent", Seeders: 5}},
		})
	}))
	defer srv.Close()

	client := New(srv.URL, "k")
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := client.SearchContext(context.Background(), "concurrent", "", []string{"b", "a"})
			if err != nil {
				errs <- err
				return
			}
			if len(res) != 1 || res[0].Title != "Concurrent" {
				errs <- context.DeadlineExceeded
			}
		}()
	}
	time.Sleep(30 * time.Millisecond)
	close(gate)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent search error: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 deduplicated upstream call, got %d", hits.Load())
	}
}

func TestSearchCacheWaiterCancellation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := searchServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-release:
			_ = json.NewEncoder(w).Encode(jackettResponse{Results: []jackettResult{{Title: "ok"}}})
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	client := New(srv.URL, "key")
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	second := make(chan error, 1)
	go func() { _, err := client.SearchContext(ctx, "q", "", nil); first <- err }()
	<-started
	go func() { _, err := client.SearchContext(context.Background(), "q", "", nil); second <- err }()
	deadline := time.After(2 * time.Second)
	for {
		client.searchCache.mu.Lock()
		waiters := 0
		for _, f := range client.searchCache.flights {
			waiters = f.waiters
		}
		client.searchCache.mu.Unlock()
		if waiters == 2 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("second caller did not join")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	cancel()
	if err := <-first; err != context.Canceled {
		t.Fatalf("first: %v", err)
	}
	close(release)
	if err := <-second; err != nil {
		t.Fatalf("second: %v", err)
	}
}

func TestSearchEndpointGenerationWhileInflight(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := searchServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.URL.Query().Get("apikey")
		if key == "old" {
			close(started)
			<-release
		}
		_ = json.NewEncoder(w).Encode(jackettResponse{Results: []jackettResult{{Title: key}}})
	}))
	defer srv.Close()
	client := New(srv.URL, "old")
	done := make(chan struct{})
	go func() { defer close(done); _, _ = client.Search("q", "", nil) }()
	<-started
	client.SetEndpoint(srv.URL, "new")
	res, err := client.Search("q", "", nil)
	if err != nil || len(res) != 1 || res[0].Title != "new" {
		t.Fatalf("new: %v %v", res, err)
	}
	close(release)
	<-done
	res, err = client.Search("q", "", nil)
	if err != nil || len(res) != 1 || res[0].Title != "new" {
		t.Fatalf("cached: %v %v", res, err)
	}
}

func TestSearchCacheEvictionAndCanceledContext(t *testing.T) {
	cache := newSearchCache(time.Minute, 2)
	now := time.Now()
	cache.now = func() time.Time { return now }
	fetch := func(ctx context.Context) ([]Result, error) { return []Result{{Title: "cached"}}, nil }
	for _, key := range []string{"a", "b"} {
		if _, err := cache.do(context.Background(), key, 0, fetch); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Second)
	}
	if _, err := cache.do(context.Background(), "c", 0, fetch); err != nil {
		t.Fatal(err)
	}
	cache.mu.Lock()
	_, a := cache.entries["a"]
	_, b := cache.entries["b"]
	_, c := cache.entries["c"]
	cache.mu.Unlock()
	if a || !b || !c {
		t.Fatalf("eviction a=%v b=%v c=%v", a, b, c)
	}
	now = now.Add(2 * time.Minute)
	if _, err := cache.do(context.Background(), "d", 0, fetch); err != nil {
		t.Fatal(err)
	}
	cache.mu.Lock()
	count := len(cache.entries)
	cache.mu.Unlock()
	if count != 1 {
		t.Fatalf("expired entries remain: %d", count)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cache.do(ctx, "cancel", 0, fetch); err != context.Canceled {
		t.Fatalf("canceled: %v", err)
	}
}

// searchServer has no list of indexers to give, so a search is one request.
func searchServer(search http.Handler) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/results") {
			http.NotFound(w, r)
			return
		}
		search.ServeHTTP(w, r)
	}))
}
