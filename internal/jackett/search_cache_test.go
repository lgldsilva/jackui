package jackett

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSearchCacheHitAndTTL(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
