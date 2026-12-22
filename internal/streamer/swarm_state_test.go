package streamer

import (
	"context"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

func TestIdleClock_FollowsTheSharedSample(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	at := func(s int) time.Time { return start.Add(time.Duration(s) * time.Second) }
	var read, written int64
	e := &entry{lastSampleAt: start}
	sample := func(s int) { e.sampleRate(at(s), func() (int64, int64) { return read, written }) }

	sample(10) // nothing since the add
	if !e.idle.down.Equal(start) || !e.idle.up.Equal(start) {
		t.Fatalf("idle since %v / %v, want the start of the empty window", e.idle.down, e.idle.up)
	}
	read = 5000
	sample(20)
	if !e.idle.down.IsZero() || !e.idle.up.Equal(start) {
		t.Fatalf("bytes came in: down=%v up=%v", e.idle.down, e.idle.up)
	}
	sample(30)
	sample(40)
	if !e.idle.down.Equal(at(20)) {
		t.Fatalf("down idle since %v, want the last moment bytes flowed", e.idle.down)
	}
	// Paused: not a stall, and the clock restarts at the first sample after it.
	e.paused = true
	sample(500)
	if !e.idle.down.IsZero() || !e.idle.up.IsZero() {
		t.Fatal("a paused torrent is not idle")
	}
	e.paused = false
	sample(600)
	if !e.idle.down.Equal(at(600)) {
		t.Fatalf("after a resume idle since %v, want %v", e.idle.down, at(600))
	}
}

func TestIdleClock_FirstSampleIsUnknown(t *testing.T) {
	e := &entry{}
	e.sampleRate(time.Unix(1_800_000_000, 0), func() (int64, int64) { return 0, 0 })
	if !e.idle.down.IsZero() || !e.idle.up.IsZero() {
		t.Fatal("one sample is no rate: idle time is unknown")
	}
}

func TestVerifyingSet(t *testing.T) {
	const h = "0123456789abcdef0123456789abcdef01234567"
	var v verifyingSet
	v.add(h, 1)      // whole torrent
	v.add(h+"-3", 1) // one file
	v.add("short", 1)
	v.add(h, -1)
	if !v.has(h) {
		t.Fatal("a pass is still running")
	}
	v.add(h+"-3", -1)
	if v.has(h) || len(v.n) != 0 {
		t.Fatalf("left over: %v", v.n)
	}
}

func TestSwarmState_NotLoaded(t *testing.T) {
	var h metainfo.Hash
	h[0] = 1
	if got := (*Streamer)(nil).SwarmState(h); got != (SwarmState{}) {
		t.Fatalf("nil streamer: %+v", got)
	}
	s := NewForTesting()
	if got := s.SwarmState(h); got != (SwarmState{}) {
		t.Fatalf("unknown torrent: %+v", got)
	}
	s.beginAddWait(h)
	if !s.SwarmState(h).FetchingMetadata {
		t.Fatal("an add is waiting for the metadata")
	}
	s.endAddWait(h)
	if s.SwarmState(h).FetchingMetadata {
		t.Fatal("nobody waits any more")
	}
}

func TestSwarmState_LiveTorrent(t *testing.T) {
	s, err := newTestStreamer(t, Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()
	tor, _, err := s.client.AddTorrentSpec(str3TorrentSpec(t))
	if err != nil {
		t.Fatalf("AddTorrentSpec: %v", err)
	}
	h := tor.InfoHash()
	since := time.Now().Add(-2 * time.Minute)
	access := time.Now().Add(-time.Hour)
	s.mu.Lock()
	s.active[h] = &entry{t: tor, lastAccess: access, lastSampleAt: since}
	s.mu.Unlock()

	got := s.SwarmState(h)
	if !got.DownIdleSince.Equal(since) || !got.UpIdleSince.Equal(since) {
		t.Fatalf("idle since %v / %v, want %v", got.DownIdleSince, got.UpIdleSince, since)
	}
	if got.FetchingMetadata || got.Checking || got.SoftPaused || got.Seeding != tor.Seeding() {
		t.Fatalf("unexpected %+v", got)
	}
	if !s.active[h].lastAccess.Equal(access) {
		t.Fatal("reading the state must not keep the torrent from the idle reaper")
	}
	if err := s.Pause(h); err != nil {
		t.Fatal(err)
	}
	if !s.SwarmState(h).SoftPaused {
		t.Fatal("soft pause not reported")
	}

	if !s.acquireVerify(context.Background(), h.HexString()+"-0") {
		t.Fatal("verify slot")
	}
	if !s.SwarmState(h).Checking {
		t.Fatal("a running verify pass must read as checking")
	}
	s.releaseVerify(h.HexString() + "-0")
	if s.SwarmState(h).Checking {
		t.Fatal("the pass is over")
	}
}

// A pass still waiting for its slot hashes nothing.
func TestAcquireVerify_WaitingIsNotChecking(t *testing.T) {
	s := NewForTesting()
	const other = "ffffffffffffffffffffffffffffffffffffffff"
	const h = "0123456789abcdef0123456789abcdef01234567"
	if !s.acquireVerify(context.Background(), other) {
		t.Fatal("first slot")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if s.acquireVerify(ctx, h) || s.verifying.has(h) {
		t.Fatal("refused slot counted as checking")
	}
	s.releaseVerify(other)
	if len(s.verifying.n) != 0 {
		t.Fatalf("left over: %v", s.verifying.n)
	}
}
