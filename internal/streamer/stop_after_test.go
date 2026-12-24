package streamer

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

// stream.stop_after_seconds / Streamer.Config.StopAfter: the grace window
// after a stream-only torrent's last viewer leaves. The read guard
// (activeReadGuard) is the floor — the first grace fire (viewerGrace, 8s)
// always lands inside it, so a shorter window could never be observed.

func TestStreamer_StopAfter_DefaultIsReadGuard(t *testing.T) {
	if got := NewForTesting().stopAfter(); got != activeReadGuard {
		t.Fatalf("stopAfter() = %s, want %s (default)", got, activeReadGuard)
	}
}

func TestStreamer_StopAfter_BelowFloorClampsToReadGuard(t *testing.T) {
	s := NewForTesting()
	s.cfg.StopAfter = 5 * time.Second
	if got := s.stopAfter(); got != activeReadGuard {
		t.Fatalf("StopAfter=5s: stopAfter() = %s, want %s (floor)", got, activeReadGuard)
	}
	s.cfg.StopAfter = -5 * time.Second
	if got := s.stopAfter(); got != activeReadGuard {
		t.Fatalf("StopAfter=-5s: stopAfter() = %s, want %s (floor absorbs negatives)", got, activeReadGuard)
	}
}

func TestStreamer_StopAfter_AboveFloorIsHonoured(t *testing.T) {
	s := NewForTesting()
	s.cfg.StopAfter = 3 * time.Minute
	if got := s.stopAfter(); got != 3*time.Minute {
		t.Fatalf("StopAfter=3m: stopAfter() = %s, want 3m", got)
	}
}

// TestStreamer_GraceTimer_HonoursConfiguredStopAfter: end-to-end with a
// window ABOVE the default — the torrent survives until the configured window
// ends (well past the 60s read guard) and is then dropped automatically, with
// no manual callback call. The default-window counterpart is step 1's
// TestGraceTimer_RearmsUntilReadGuardPasses.
func TestStreamer_GraceTimer_HonoursConfiguredStopAfter(t *testing.T) {
	const window = 2 * time.Minute // the CONFIGURED window; the wait bounds are literal (not derived from stopAfter()) so a regression of the knob back to 60s cannot still pass
	tor := newTestTorrent(t)       // real-time client, outside the bubble
	synctest.Test(t, func(t *testing.T) {
		s := NewForTesting()
		s.cfg.StopAfter = window
		h := metainfo.Hash{0x41}
		e := &entry{t: tor}
		startGraceFixture(s, h, e)

		time.Sleep(viewerGrace) // first fire: inside the configured window → refuse + re-arm
		synctest.Wait()
		if !graceEntryActive(s, h) {
			t.Fatal("dropped before the configured window ended")
		}

		// One second before the 2-minute window ends: still active.
		time.Sleep(window - time.Second - viewerGrace)
		synctest.Wait()
		if !graceEntryActive(s, h) {
			t.Fatal("dropped 1s before the configured 2-minute window ended")
		}

		// One second past it: the re-armed timer drops it on its own.
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if graceEntryActive(s, h) {
			t.Fatal("configured 2-minute window elapsed without the automatic drop")
		}
	})
}
