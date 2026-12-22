package main

import (
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// A limit stored or changed while the torrent runs reaches it at once, and a
// store with rows of an unusable hash does not break the wiring.
func TestWireTorrentLimits(t *testing.T) {
	pool := dbtest.NewDB(t)
	dbtest.SeedUsers(t, pool, 1)
	store, err := downloads.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	s := streamer.NewForTesting()
	h, closeTorrent := s.SeedActiveForTesting("limits", time.Now())
	defer closeTorrent()
	wireTorrentLimits(s, store)
	for _, want := range []int64{1000, 2000, 0} {
		for _, hash := range []string{h.HexString(), "not-a-hash"} {
			if _, err := store.Add(t.Context(), downloads.AddParams{UserID: 1, InfoHash: hash, Magnet: "magnet:x",
				Files: downloads.WholeTorrent(), DownLimit: &want}); err != nil {
				t.Fatal(err)
			}
		}
		if down, _ := s.TorrentLimitsForTesting(h); down != want {
			t.Errorf("limit in force = %d, want %d", down, want)
		}
	}
}
