package main

import (
	"context"
	"errors"
	"testing"

	"github.com/lgldsilva/jackui/internal/streamer"
)

func TestSkipArchivedSeeds(t *testing.T) {
	entries := []streamer.SeedEntry{{InfoHash: "AAAA"}, {InfoHash: "bbbb"}}
	only := func(context.Context) (map[string]bool, error) { return map[string]bool{"aaaa": true}, nil }
	got := skipArchivedSeeds(context.Background(), entries, only)
	if len(got) != 1 || got[0].InfoHash != "bbbb" {
		t.Fatalf("got %v, want only the non-archived seed", got)
	}
	failing := func(context.Context) (map[string]bool, error) { return nil, errors.New("db down") }
	if got := skipArchivedSeeds(context.Background(), entries, failing); len(got) != 2 {
		t.Fatalf("a failed lookup must resume everything, got %v", got)
	}
	if got := skipArchivedSeeds(context.Background(), entries, nil); len(got) != 2 {
		t.Fatalf("no lister resumes everything, got %v", got)
	}
}
