package main

import (
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// Q: streamerTorrentMeta.Complete is a GATE on the subtitle status poll —
// reached by GET /api/stream/:hash/:file/subtitles/auto (the maybeKickRefine
// pre-check, and RefineOnComplete's own self-guard when it kicks). A poll is
// monitoring, not use: it must NOT stamp the entry's lastAccess, or every
// "ready" poll would keep re-arming the post-viewer stop-after window. Uses
// the REAL adapter against a testing streamer; the stamp is not observable
// from outside the streamer, hence LastAccessForTesting.
func TestStreamerTorrentMetaComplete_DoesNotStampLastAccess(t *testing.T) {
	s := streamer.NewForTesting()
	stamp := time.Now().Add(-time.Minute)
	h, cleanup := s.SeedActiveForTesting("meta-complete-stamp.bin", stamp)
	defer cleanup()

	_ = streamerTorrentMeta{s: s}.Complete(h, 0) // the read happens regardless of the decision

	got, ok := s.LastAccessForTesting(h)
	if !ok {
		t.Fatal("seeded torrent missing from the active set")
	}
	if !got.Equal(stamp) {
		t.Fatalf("Complete stamped lastAccess: got %v want %v", got, stamp)
	}
}
