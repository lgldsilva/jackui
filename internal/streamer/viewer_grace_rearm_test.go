package streamer

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

// The grace-timer tests run inside a synctest bubble so the read-guard window
// is virtual time. The torrent handle comes from newTestTorrent, whose client
// lives in real time OUTSIDE the bubble: the drop path calls t.Drop(), and
// keeping the client's own goroutines out of the bubble keeps the fake clock
// deterministic and the side effect trivial.

// graceEntryActive reports whether hash is still in s.active.
func graceEntryActive(s *Streamer, h metainfo.Hash) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.active[h]
	return ok
}

// graceEntryState snapshots the grace-timer fields under s.mu.
func graceEntryState(s *Streamer, e *entry) (gen uint64, timer *time.Timer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return e.dropGen, e.dropTimer
}

// startGraceFixture registers a stream-only entry and walks it through
// acquire → release, so a grace timer is pending on return.
func startGraceFixture(s *Streamer, h metainfo.Hash, e *entry) {
	s.mu.Lock()
	s.active[h] = e
	s.mu.Unlock()
	s.AcquireViewer(h)
	s.ReleaseViewer(h)
}

// TestGraceTimer_RearmsUntilReadGuardPasses is the regression proof for the
// generation-based grace timer: the old one-shot callback refused the drop
// (recent read) WITHOUT re-arming, so nothing ever dropped the torrent until
// the 30-min idle reaper. The re-armed callback must complete the drop with
// no manual call.
func TestGraceTimer_RearmsUntilReadGuardPasses(t *testing.T) {
	tor := newTestTorrent(t)
	synctest.Test(t, func(t *testing.T) {
		s := leaseTestStreamer()
		h := metainfo.Hash{0x31}
		e := &entry{t: tor}
		startGraceFixture(s, h, e)
		gen, timer := graceEntryState(s, e)
		if timer == nil {
			t.Fatal("release must arm the grace timer")
		}

		// First fire, viewerGrace after release: inside the read guard —
		// refuse AND re-arm.
		time.Sleep(viewerGrace)
		synctest.Wait()
		if !graceEntryActive(s, h) {
			t.Fatal("first fire dropped a torrent read within stopAfter()")
		}
		regen, rearmed := graceEntryState(s, e)
		if regen != gen+1 || rearmed == nil || rearmed == timer {
			t.Fatalf("first fire must re-arm a NEW timer: gen %d → %d, timer=%v", gen, regen, rearmed)
		}

		// Just before the read-guard window closes: still active.
		time.Sleep(s.stopAfter() - viewerGrace - time.Second)
		synctest.Wait()
		if !graceEntryActive(s, h) {
			t.Fatal("dropped one second before the read guard expired")
		}

		// Past the window: dropped with NO manual call (the regression).
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if graceEntryActive(s, h) {
			t.Fatal("re-armed grace timer did not drop the idle torrent")
		}
	})
}

// TestGraceTimer_ReadDuringWaitPostponesDrop: a read during the wait moves the
// drop a full stopAfter() forward from that read — the re-armed callback
// recomputes the window from lastAccess every time it fires.
func TestGraceTimer_ReadDuringWaitPostponesDrop(t *testing.T) {
	tor := newTestTorrent(t)
	synctest.Test(t, func(t *testing.T) {
		s := leaseTestStreamer()
		h := metainfo.Hash{0x32}
		e := &entry{t: tor}
		startGraceFixture(s, h, e)

		time.Sleep(viewerGrace) // fire 1: refuse + re-arm
		synctest.Wait()

		// A reader hits the torrent stopAfter()/2 after acquire.
		time.Sleep(s.stopAfter()/2 - viewerGrace)
		s.mu.Lock()
		e.lastAccess = time.Now()
		s.mu.Unlock()

		// The pre-read deadline (acquire + stopAfter) passes: still active.
		time.Sleep(s.stopAfter()/2 + time.Second)
		synctest.Wait()
		if !graceEntryActive(s, h) {
			t.Fatal("drop used the pre-read deadline instead of restarting from the read")
		}

		// The new deadline (read + stopAfter) passes: dropped.
		time.Sleep(s.stopAfter() / 2)
		synctest.Wait()
		if graceEntryActive(s, h) {
			t.Fatal("re-armed timer did not complete the drop after the postponed window")
		}
	})
}

// TestGraceTimer_ObsoleteCallbackDoesNotDisturbNewTimer: a superseded callback
// (generation A) must bail without touching the entry — the live timer (B)
// keeps its state and completes the drop normally.
func TestGraceTimer_ObsoleteCallbackDoesNotDisturbNewTimer(t *testing.T) {
	tor := newTestTorrent(t)
	synctest.Test(t, func(t *testing.T) {
		s := leaseTestStreamer()
		h := metainfo.Hash{0x33}
		e := &entry{t: tor}
		startGraceFixture(s, h, e) // timer A
		genA, timerA := graceEntryState(s, e)
		s.AcquireViewer(h)
		s.ReleaseViewer(h) // timer B
		genB, timerB := graceEntryState(s, e)
		if genB != genA+2 || timerB == nil || timerB == timerA {
			t.Fatalf("re-acquire+release must install a fresh timer: genA=%d genB=%d", genA, genB)
		}

		// Old lastAccess so ONLY the generation check can save the entry.
		s.mu.Lock()
		e.lastAccess = time.Now().Add(-2 * s.stopAfter())
		s.mu.Unlock()

		// The stale callback (armed with genA) running late must be a no-op.
		s.dropIfStillIdle(h, e, genA)
		if !graceEntryActive(s, h) {
			t.Fatal("stale callback dropped the entry")
		}
		regen, regot := graceEntryState(s, e)
		if regen != genB || regot != timerB {
			t.Fatalf("stale callback disturbed the live timer: gen=%d timer=%v", regen, regot)
		}

		// The live timer B completes the drop normally.
		time.Sleep(viewerGrace + time.Second)
		synctest.Wait()
		if graceEntryActive(s, h) {
			t.Fatal("live timer B did not drop the entry")
		}
	})
}

// TestGraceTimer_EntryReplacedDuringWait: when the entry is swapped while a
// grace timer is pending, the old callback must leave the fresh entry alone.
func TestGraceTimer_EntryReplacedDuringWait(t *testing.T) {
	tor := newTestTorrent(t)
	synctest.Test(t, func(t *testing.T) {
		s := leaseTestStreamer()
		h := metainfo.Hash{0x34}
		old := &entry{t: tor}
		startGraceFixture(s, h, old)

		// Adversarial replace: swap the map value WITHOUT cancelling the
		// pending timer — the identity check is the only defense.
		fresh := &entry{t: tor, lastAccess: time.Now()}
		s.mu.Lock()
		s.active[h] = fresh
		s.mu.Unlock()

		time.Sleep(2 * s.stopAfter())
		synctest.Wait()

		s.mu.Lock()
		got, freshTimer, freshViewers := s.active[h], fresh.dropTimer, fresh.viewers
		s.mu.Unlock()
		if got != fresh {
			t.Fatal("old grace callback removed or replaced the fresh entry")
		}
		if freshTimer != nil || freshViewers != 0 {
			t.Fatalf("old grace callback disturbed the fresh entry: timer=%v viewers=%d", freshTimer, freshViewers)
		}
	})
}

// TestGraceTimer_ProtectedDuringWait: a torrent that became a background
// download or a pinned seed during the wait is kept, and the grace timer is
// cleared — the refusal is terminal, no pointless re-arming.
func TestGraceTimer_ProtectedDuringWait(t *testing.T) {
	for _, tc := range []struct {
		name    string
		protect func(s *Streamer, h metainfo.Hash, tor *torrent.Torrent)
	}{
		{"background download", func(s *Streamer, _ metainfo.Hash, tor *torrent.Torrent) {
			s.RegisterDownload(tor.Name())
		}},
		{"pinned seed", func(s *Streamer, _ metainfo.Hash, tor *torrent.Torrent) {
			// shouldKeepSeeding looks pinnedSeeds up by the REAL torrent hash.
			s.PinSeed(tor.InfoHash())
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tor := newTestTorrent(t)
			synctest.Test(t, func(t *testing.T) {
				s := leaseTestStreamer()
				h := metainfo.Hash{0x35}
				e := &entry{t: tor}
				startGraceFixture(s, h, e)

				tc.protect(s, h, tor)
				time.Sleep(s.stopAfter() + time.Second)
				synctest.Wait()

				if !graceEntryActive(s, h) {
					t.Fatalf("%s: protected torrent was dropped", tc.name)
				}
				if _, timer := graceEntryState(s, e); timer != nil {
					t.Fatalf("%s: terminal refusal must clear the timer, not re-arm", tc.name)
				}
			})
		})
	}
}

// TestDropIdleTimerLocked_InvalidatesFiredCallback: cancelling the grace timer
// must also obsolete a callback that already fired and is waiting on s.mu —
// Timer.Stop alone does not reach a running callback.
func TestDropIdleTimerLocked_InvalidatesFiredCallback(t *testing.T) {
	tor := newTestTorrent(t)
	synctest.Test(t, func(t *testing.T) {
		s := leaseTestStreamer()
		h := metainfo.Hash{0x36}
		e := &entry{t: tor}
		startGraceFixture(s, h, e)
		gen, _ := graceEntryState(s, e)

		s.dropIdleTimerLocked(e) // what the acquire path installs
		newGen, timer := graceEntryState(s, e)
		if timer != nil || newGen != gen+1 {
			t.Fatalf("dropIdleTimerLocked must stop+nil the timer and bump gen: timer=%v gen %d→%d", timer, gen, newGen)
		}

		// Old lastAccess so ONLY the generation check can save the entry.
		s.mu.Lock()
		e.lastAccess = time.Now().Add(-2 * s.stopAfter())
		s.mu.Unlock()
		s.dropIfStillIdle(h, e, gen) // the fired callback, finally scheduled
		if !graceEntryActive(s, h) {
			t.Fatal("invalidated callback dropped the entry after cancellation")
		}
	})
}
