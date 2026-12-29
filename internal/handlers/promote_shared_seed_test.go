package handlers

import (
	"testing"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// Promoting without "keep seeding" ends the user's own seed, not the one
// another user still has of the same torrent.
func TestPromoteWithoutSeedingKeepsTheSeedOfAnotherUser(t *testing.T) {
	var h metainfo.Hash
	if err := h.FromHexString(hgAValidHash); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		otherUser int
		stopped   bool
		status    string
		pinned    bool
	}{
		"another user seeds":        {otherUser: 7, pinned: true},
		"another user stopped":      {otherUser: 7, stopped: true},
		"another user waits":        {otherUser: 7, status: downloads.StatusQueued},
		"only the user's own files": {otherUser: 0},
	} {
		t.Run(name, func(t *testing.T) {
			store, s := hgAStore(t), streamer.NewForTesting()
			d := mustCreateDownload(t, store, hgAValidHash, downloads.StatusCompleted)
			other, err := store.Create(t.Context(), downloads.Download{UserID: tc.otherUser, InfoHash: hgAValidHash, FileIndex: 1, Magnet: "m"})
			if err != nil {
				t.Fatal(err)
			}
			status := downloads.StatusCompleted
			if tc.status != "" {
				status = tc.status
			}
			if err := store.SetStatus(t.Context(), tc.otherUser, other.ID, status); err != nil {
				t.Fatal(err)
			}
			if tc.stopped {
				if err := store.StopSeed(t.Context(), tc.otherUser, other.ID); err != nil {
					t.Fatal(err)
				}
			}
			d.Status = downloads.StatusCompleted
			s.PinSeed(h)
			opts := &promoteOpts{s: s, store: store}
			if got := seededByOthers(opts, &d, h); got != tc.pinned {
				t.Errorf("seeded by others = %v, want %v", got, tc.pinned)
			}
			if seededByOthers(&promoteOpts{s: streamer.NewForTesting(), store: store}, &d, h) {
				t.Error("a finished torrent nobody seeds counts as a seed")
			}
			applySeedingAfterPromote(opts, &d)
			if got := s.IsSeedPinned(h); got != tc.pinned {
				t.Errorf("seed kept = %v, want %v", got, tc.pinned)
			}
			own, err := store.Get(t.Context(), d.UserID, d.ID)
			if err != nil {
				t.Fatal(err)
			}
			if own.SeedStoppedAt == nil {
				t.Error("the user's own row was not marked as stopped")
			}
		})
	}
}
