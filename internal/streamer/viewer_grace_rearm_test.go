package streamer

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"path/filepath"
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

// TestGraceTimer_ReaperDoesNotPreemptTheWindow: an entry with a pending grace
// timer IS inside its stop_after window — the idle reaper must leave it to the
// timer, which re-arms until the window has really passed and re-checks every
// protection before dropping (idle_minutes=1 + stop_after_seconds=180 used to
// make the reaper drop the torrent 1min after the last viewer left, although
// the configured window was 3min).
func TestGraceTimer_ReaperDoesNotPreemptTheWindow(t *testing.T) {
	tor := newTestTorrent(t)
	synctest.Test(t, func(t *testing.T) {
		s := leaseTestStreamer()
		s.cfg.StopAfter = 180 * time.Second
		s.cfg.IdleTimeout = 60 * time.Second
		h := metainfo.Hash{0x37}
		e := &entry{t: tor}
		startGraceFixture(s, h, e) // acquire + release arms the grace timer

		// 61s after the release: read-idle past IdleTimeout, but the 180s
		// grace window is still open — the reaper must not touch the entry.
		time.Sleep(61 * time.Second)
		for _, d := range s.dropIdleTorrents(time.Now()) {
			if d == h {
				t.Fatal("idle reaper dropped a torrent whose grace timer is still pending")
			}
		}
		if !graceEntryActive(s, h) {
			t.Fatal("idle reaper removed an entry with a pending grace timer")
		}

		// 181s since the release: the window has really passed — the grace
		// timer itself completes the drop, with no reaper involvement.
		time.Sleep(120 * time.Second)
		synctest.Wait()
		if graceEntryActive(s, h) {
			t.Fatal("grace timer did not drop the torrent once stopAfter() elapsed")
		}
	})
}

// TestGraceTimer_ViewerWithoutAcquireClearsTheFiredTimer: the defensive
// viewers > 0 refusal must clear the FIRED timer field — dropTimer != nil
// means "a timer is really pending", and the idle reaper skips entries with a
// pending timer. An embedder that raises viewers without AcquireViewerFor (no
// timer cancel, no generation bump) would otherwise leave a stale fired-timer
// reference that keeps the reaper off the entry forever.
func TestGraceTimer_ViewerWithoutAcquireClearsTheFiredTimer(t *testing.T) {
	tor := newTestTorrent(t)
	synctest.Test(t, func(t *testing.T) {
		s := leaseTestStreamer()
		s.cfg.IdleTimeout = 60 * time.Second
		h := metainfo.Hash{0x3D}
		e := &entry{t: tor}
		startGraceFixture(s, h, e) // acquire → release arms the timer

		// An embedder raises viewers directly: no timer cancel, no gen bump.
		s.mu.Lock()
		e.viewers = 1
		s.mu.Unlock()

		// Past the default 60s window: the fired callback refused (viewer) and
		// kept the entry — the fired timer must NOT still read as pending.
		time.Sleep(61 * time.Second)
		synctest.Wait()
		if !graceEntryActive(s, h) {
			t.Fatal("viewer refusal dropped the entry")
		}
		s.mu.Lock()
		timer := e.dropTimer
		s.mu.Unlock()
		if timer != nil {
			t.Fatal("fired grace timer left as pending — the reaper would skip this entry forever")
		}

		// Consequence: with the stale reference cleared, the normal reaper
		// bounds apply — a dead lease (leaseAt past its TTL) and read-idle
		// past IdleTimeout are reclaimable by the reaper.
		s.mu.Lock()
		old := time.Now().Add(-2 * time.Hour)
		e.lastAccess = old
		e.leaseAt = old
		s.mu.Unlock()
		s.dropIdleTorrents(time.Now())
		if graceEntryActive(s, h) {
			t.Fatal("idle reaper could not reclaim an entry whose fired timer was cleared")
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

		// Old lastAccess AND release stamp so ONLY the generation check can
		// save the entry: both anchors of the grace window must age out
		// before a fire may drop (the release anchor alone would otherwise
		// keep the live timer re-arming — correctly).
		s.mu.Lock()
		old := time.Now().Add(-2 * s.stopAfter())
		e.lastAccess = old
		e.releasedAt = old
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

		// Old lastAccess AND release stamp so ONLY the generation check can
		// save the entry: with both anchors aged, a callback without the
		// generation check would DROP — surviving with a nil timer (no
		// re-arm) is the proof the generation check did it.
		s.mu.Lock()
		old := time.Now().Add(-2 * s.stopAfter())
		e.lastAccess = old
		e.releasedAt = old
		s.mu.Unlock()
		s.dropIfStillIdle(h, e, gen) // the fired callback, finally scheduled
		if !graceEntryActive(s, h) {
			t.Fatal("invalidated callback dropped the entry after cancellation")
		}
		s.mu.Lock()
		timer = e.dropTimer
		s.mu.Unlock()
		if timer != nil {
			t.Fatal("stale callback re-armed a timer; only the generation check can produce a silent keep")
		}
	})
}

// TestGraceTimer_LongPauseBeforeReleaseWaitsTheFullWindow: the grace window
// starts when the LAST VIEWER LEAVES — a paused player (lease held, no reads
// for minutes) still gets the FULL default window after its release, instead
// of being dropped viewerGrace after the player closes because the last read
// was already old. Bounds are literal for the DEFAULT 60s window.
func TestGraceTimer_LongPauseBeforeReleaseWaitsTheFullWindow(t *testing.T) {
	tor := newTestTorrent(t)
	synctest.Test(t, func(t *testing.T) {
		s := leaseTestStreamer()
		h := metainfo.Hash{0x3A}
		e := &entry{t: tor}
		s.mu.Lock()
		s.active[h] = e
		s.mu.Unlock()

		// A paused player: lease acquired, then NO reads for 5 minutes.
		s.AcquireViewer(h)
		time.Sleep(5 * time.Minute)
		s.ReleaseViewer(h)

		// 59s after the release the 60s window is still running — even though
		// the last READ was 5min+59s ago. (Without a release anchor the first
		// fire dropped the torrent 8s after the player closed.)
		time.Sleep(59 * time.Second)
		synctest.Wait()
		if !graceEntryActive(s, h) {
			t.Fatal("torrent dropped 59s after the last viewer left, inside the 60s window")
		}

		// 61s — past the window: gone.
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if graceEntryActive(s, h) {
			t.Fatal("torrent still active 61s after the last viewer left")
		}
	})
}

// errConnector is a driver.Connector whose Connect always fails. The store
// built on it is fail-closed — ANY store error counts as "favourite"
// (FavoritesStore.IsFavorite) — exactly what the pinning test below needs:
// no registered driver, no network, no database file.
type errConnector struct{}

func (errConnector) Connect(context.Context) (driver.Conn, error) {
	return nil, errors.New("no database in this test")
}

func (errConnector) Driver() driver.Driver { return nil }

// TestGraceTimer_FavouriteIsNotExempt: favouriting protects the cached data
// from eviction — it does NOT keep the torrent active. The grace path never
// consults s.favs, so a favourited stream-only torrent is dropped once the
// window passes, exactly like any other stream-only torrent.
func TestGraceTimer_FavouriteIsNotExempt(t *testing.T) {
	// sql.OpenDB starts pool goroutines — build the store OUTSIDE the bubble.
	db := sql.OpenDB(errConnector{})
	t.Cleanup(func() { db.Close() })
	favs, err := NewFavorites(db) // wraps the pool with dbutil internally
	if err != nil {
		t.Fatalf("NewFavorites: %v", err)
	}

	tor := newTestTorrent(t)
	synctest.Test(t, func(t *testing.T) {
		s := leaseTestStreamer()
		s.favs = favs
		// Pin the fixture: the erroring store reports ANY name as favourite
		// (fail-closed), so the torrent below really counts as "a favourite".
		if !s.isFavoriteBG(tor.Name()) {
			t.Fatal("fixture broken: the always-erroring store must report the torrent as a favourite")
		}

		h := metainfo.Hash{0x3B}
		e := &entry{t: tor}
		startGraceFixture(s, h, e)

		// The full default window after the release: gone, favourite or not.
		time.Sleep(61 * time.Second)
		synctest.Wait()
		if graceEntryActive(s, h) {
			t.Fatal("favourited stream-only torrent was kept past the grace window")
		}
	})
}

// TestGraceTimer_DropStampsTheLruMtime: the grace exit must stamp the LRU
// mtime exactly like the idle reaper does — watched torrents now leave through
// the timer, and a stale directory mtime would make the cache evict a
// recently watched torrent before an older one. With no reads after the
// acquire, lastAccess IS the acquire time, so that is the expected stamp.
func TestGraceTimer_DropStampsTheLruMtime(t *testing.T) {
	tor := newTestTorrentNamed(t, "lru-stamp-torrent")
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		s := leaseTestStreamer()
		s.cfg.DataDir = dir
		h := metainfo.Hash{0x3C}
		e := &entry{t: tor}
		// The on-disk entry dir exists with a clearly older mtime (last
		// verification) — the drop stamp must overwrite it with lastAccess.
		// os.Chtimes with the fake clock's times on a real temp dir is fine
		// under synctest.
		p := filepath.Join(dir, tor.Name())
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		ancient := time.Now().Add(-48 * time.Hour)
		if err := os.Chtimes(p, ancient, ancient); err != nil {
			t.Fatal(err)
		}

		startGraceFixture(s, h, e) // acquire → release arms the timer; no reads
		s.mu.Lock()
		want := e.lastAccess
		s.mu.Unlock()

		time.Sleep(61 * time.Second) // the default 60s window passes
		synctest.Wait()
		if graceEntryActive(s, h) {
			t.Fatal("grace timer did not drop the torrent")
		}
		info, err := os.Stat(p)
		if err != nil {
			t.Fatalf("entry dir vanished: %v", err)
		}
		if !info.ModTime().Equal(want) {
			t.Fatalf("grace drop did not stamp the LRU mtime: got %s, want lastAccess %s",
				info.ModTime().Format(time.RFC3339Nano), want.Format(time.RFC3339Nano))
		}
	})
}
