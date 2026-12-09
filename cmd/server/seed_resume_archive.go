package main

import (
	"context"
	"database/sql"
	"log"
	"strings"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// archivedOnlyLister lists the info hashes whose download rows are all
// archived (downloads.Store.ArchivedOnlyHashes).
type archivedOnlyLister func(ctx context.Context) (map[string]bool, error)

// archivedOnlyFromDB reads the archived-only hashes straight from the shared
// pool: resumeSeeding runs in its own goroutine before the downloads store is
// necessarily wired into deps.
func archivedOnlyFromDB(db *sql.DB) archivedOnlyLister {
	return func(ctx context.Context) (map[string]bool, error) {
		st, err := downloads.New(db)
		if err != nil {
			return nil, err
		}
		return st.ArchivedOnlyHashes(ctx)
	}
}

// skipArchivedSeeds drops the persisted seeds whose download rows are all
// archived: an item archived on an edge node (no worker there to drop it) or
// just before a restart must not come back seeding. The primary's archive
// sweep removes the stale record. A failed read resumes everything (the
// sweep still stops an archived torrent within a sweep period).
func skipArchivedSeeds(ctx context.Context, entries []streamer.SeedEntry, list archivedOnlyLister) []streamer.SeedEntry {
	if list == nil {
		return entries
	}
	archived, err := list(ctx)
	if err != nil {
		log.Printf("Warning: resume seeding: archived lookup failed: %v", err)
		return entries
	}
	out := entries[:0:0]
	for _, e := range entries {
		if archived[strings.ToLower(e.InfoHash)] {
			continue
		}
		out = append(out, e)
	}
	return out
}
