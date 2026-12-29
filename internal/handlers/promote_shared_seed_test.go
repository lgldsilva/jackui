package handlers

import (
	"bytes"
	"log"
	"os"
	"strings"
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

// When the user's own row could not be marked as stopped, opening the torrent
// again for the other user would seed the promoted file as well.
func TestPromoteDoesNotReopenASeedItCouldNotStop(t *testing.T) {
	var h metainfo.Hash
	if err := h.FromHexString(hgAValidHash); err != nil {
		t.Fatal(err)
	}
	pool := seededPool(t)
	store, err := downloads.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	s := streamer.NewForTesting()
	d := mustCreateDownload(t, store, hgAValidHash, downloads.StatusCompleted)
	d.Status = downloads.StatusCompleted
	other, err := store.Create(t.Context(), downloads.Download{UserID: 7, InfoHash: hgAValidHash, FileIndex: 1, Magnet: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetStatus(t.Context(), 7, other.ID, downloads.StatusCompleted); err != nil {
		t.Fatal(err)
	}
	s.PinSeed(h)
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	promote := func() string {
		logged.Reset()
		applySeedingAfterPromote(&promoteOpts{s: s, store: store}, &d)
		return logged.String()
	}

	if _, err := pool.ExecContext(t.Context(), `ALTER TABLE downloads ADD CONSTRAINT no_stop CHECK (seed_stopped_at IS NULL)`); err != nil {
		t.Fatal(err)
	}
	if got := promote(); !strings.Contains(got, "not reopened") || strings.Contains(got, "reseed") {
		t.Errorf("stop refused: log = %q", got)
	}
	if !s.IsSeedPinned(h) {
		t.Error("the other user's seed was stopped")
	}
	if _, err := pool.ExecContext(t.Context(), `ALTER TABLE downloads DROP CONSTRAINT no_stop`); err != nil {
		t.Fatal(err)
	}
	// The test streamer has no client, so the attempt to reopen is what is logged.
	if got := promote(); !strings.Contains(got, "reseed") {
		t.Errorf("stop recorded: log = %q, want an attempt to reopen", got)
	}
}
