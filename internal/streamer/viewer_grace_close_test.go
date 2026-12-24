package streamer

import (
	"testing"

	"github.com/anacrolix/torrent/metainfo"
)

// Shutdown vs. grace-timer races. A bare &Streamer{} cannot call Close() (nil
// client), so these use newTestStreamer — a real client on an ephemeral port —
// with a throwaway torrent handle from newTestTorrent for the entry.

// closeFixture builds a real Streamer, registers a stream-only entry and walks
// it through acquire → release so a grace timer is pending on return.
func closeFixture(t *testing.T) (*Streamer, metainfo.Hash, *entry) {
	t.Helper()
	tor := newTestTorrent(t)
	s, err := newTestStreamer(t, Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h := metainfo.Hash{0x41}
	e := &entry{t: tor}
	s.mu.Lock()
	s.active[h] = e
	s.mu.Unlock()
	s.AcquireViewer(h)
	s.ReleaseViewer(h)
	return s, h, e
}

// TestGraceTimer_CloseInvalidatesThePendingTimer: Close() must cancel every
// pending grace timer AND keep an already-fired callback (generation captured
// before the close) from dropping the entry afterwards.
func TestGraceTimer_CloseInvalidatesThePendingTimer(t *testing.T) {
	s, h, e := closeFixture(t)
	s.mu.Lock()
	gen := e.dropGen
	s.mu.Unlock()

	s.Close()

	s.mu.Lock()
	timer := e.dropTimer
	s.mu.Unlock()
	if timer != nil {
		t.Fatal("Close left a pending grace timer behind")
	}

	s.dropIfStillIdle(h, e, gen) // the fired callback, running after the close
	if !graceEntryActive(s, h) {
		t.Fatal("stale callback dropped the entry after Close")
	}
}

// TestGraceTimer_ReleaseAfterCloseDoesNotArm: a handler goroutine that
// outlived the HTTP drain can still release a viewer lease after Close(). That
// release must not arm a new grace timer — it would fire after s.client.Close()
// and call Drop().
func TestGraceTimer_ReleaseAfterCloseDoesNotArm(t *testing.T) {
	s, h, e := closeFixture(t)
	s.Close()

	s.AcquireViewerFor(h, "u1:playback")
	scheduled, _ := s.ReleaseViewerFor(h, "u1:playback")
	if scheduled {
		t.Fatal("a release after Close scheduled a grace drop")
	}
	s.mu.Lock()
	timer := e.dropTimer
	s.mu.Unlock()
	if timer != nil {
		t.Fatal("a release after Close installed a drop timer")
	}
}
