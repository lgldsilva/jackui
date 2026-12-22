package streamer

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// fetch downloads mi through a new streamer, the way a restart would start it,
// and returns how long it took. wire runs before the add, start after it.
func fetch(t *testing.T, seed *torrent.Client, mi *metainfo.MetaInfo, wire func(*Streamer), start func(*Streamer)) time.Duration {
	t.Helper()
	s, err := NewLoopbackForTesting(t.TempDir(), storage.NewMMap(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer s.client.Close()
	wire(s)
	if _, err := s.AddMetainfo(t.Context(), mi); err != nil {
		t.Fatal(err)
	}
	start(s)
	tor, _ := s.client.Torrent(mi.HashInfoBytes())
	began := time.Now()
	tor.DownloadAll()
	tor.AddClientPeer(seed)
	select {
	case <-tor.Complete().On():
	case <-time.After(60 * time.Second):
		t.Fatalf("stuck at %d bytes", tor.BytesCompleted())
	}
	return time.Since(began)
}

// 4 MiB at 1 MiB/s take 3 s: the first one is the bucket. A viewer gets them at
// full speed.
func TestStoredLimitSlowsTheTorrentFromItsStart(t *testing.T) {
	dir := t.TempDir()
	mi := loopbackPayload(t, dir, 4<<20)
	seed := loopbackClient(t, loopbackConfig(dir))
	if tor, err := seed.AddTorrent(mi); err != nil {
		t.Fatal(err)
	} else if err := tor.VerifyDataContext(t.Context()); err != nil || tor.BytesMissing() != 0 {
		t.Fatalf("the seeder misses %d bytes, %v", tor.BytesMissing(), err)
	}
	hash := mi.HashInfoBytes()
	wire := func(s *Streamer) {
		s.SetTorrentLimits(func(_ context.Context, asked string) (int64, int64, error) {
			if asked != hash.HexString() {
				t.Errorf("asked for %s", asked)
			}
			return 1 << 20, 0, nil
		})
	}
	if took := fetch(t, seed, mi, wire, func(*Streamer) {}); took < 2500*time.Millisecond {
		t.Errorf("a limited torrent took %s", took)
	}
	if took := fetch(t, seed, mi, wire, func(s *Streamer) { s.AcquireViewerFor(hash, "u1:x") }); took > 2*time.Second {
		t.Errorf("a watched torrent took %s", took)
	}
}

// The entry of a torrent may outlive its handle.
func TestTheLimitFollowsTheTorrentToANewHandle(t *testing.T) {
	dir := t.TempDir()
	mi := loopbackPayload(t, dir, 4<<20)
	seed := loopbackClient(t, loopbackConfig(dir))
	if tor, err := seed.AddTorrent(mi); err != nil {
		t.Fatal(err)
	} else if err := tor.VerifyDataContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	down := false // the database, once the first handle has its limits
	took := fetch(t, seed, mi, func(s *Streamer) {
		s.SetTorrentLimits(func(context.Context, string) (int64, int64, error) {
			if down {
				return 0, 0, errors.New("database down")
			}
			return 1 << 20, 0, nil
		})
	}, func(s *Streamer) {
		old, _ := s.client.Torrent(mi.HashInfoBytes())
		old.Drop()
		down = true
		if _, err := s.AddMetainfo(t.Context(), mi); err != nil {
			t.Fatal(err)
		}
		if now := s.activeEntry(mi.HashInfoBytes()).t; now == old {
			t.Fatal("the handle is still the old one")
		}
	})
	if took < 2500*time.Millisecond {
		t.Errorf("a limited torrent took %s", took)
	}
}

func TestAFailedLimitReadIsTriedAgain(t *testing.T) {
	s := ctlStreamer(t, Config{IdleTimeout: 24 * time.Hour})
	hash, other := ctlAdd(t, s, "one").InfoHash(), ctlAdd(t, s, "two").InfoHash()
	limit, down, asked := int64(1), false, 0
	s.SetTorrentLimits(func(context.Context, string) (int64, int64, error) {
		asked++
		if down {
			return 0, 0, errors.New("database down")
		}
		return limit, limit, nil
	})
	limit, down = 2, true
	s.ApplyAllTorrentLimits()
	asked = 0
	s.gcTick(time.Now())
	if asked != 1 {
		t.Errorf("asked a database that is down %d times", asked)
	}
	wantInForce(t, s, hash, "while down", 1, 1)
	down, asked = false, 0
	s.gcTick(time.Now())
	s.gcTick(time.Now())
	if asked != 2 {
		t.Errorf("asked %d times, want once for each torrent", asked)
	}
	wantInForce(t, s, hash, "back up", 2, 2)
	wantInForce(t, s, other, "back up", 2, 2)
}

// An older read that ends after the newest one failed does not settle it.
func TestAnOlderReadDoesNotHideAFailedOne(t *testing.T) {
	s := ctlStreamer(t, Config{IdleTimeout: 24 * time.Hour})
	hash := ctlAdd(t, s, "one").InfoHash()
	entered, finish := make(chan struct{}), make(chan struct{})
	var reads atomic.Int64
	s.SetTorrentLimits(func(context.Context, string) (int64, int64, error) {
		n := reads.Add(1)
		switch n {
		case 2:
			close(entered)
			<-finish
		case 3:
			return 0, 0, errors.New("database down")
		}
		return n, n, nil
	})
	done := make(chan struct{})
	go func() { s.ApplyTorrentLimits(hash); close(done) }()
	<-entered
	s.ApplyTorrentLimits(hash)
	close(finish)
	<-done
	s.gcTick(time.Now())
	wantInForce(t, s, hash, "after the tick", 4, 4)
}

// A publication renews its lease for as long as it runs.
func TestAPublicationDoesNotKeepAClosedTabWatching(t *testing.T) {
	s, hash := limitedTorrent(t)
	s.AcquireViewerFor(hash, "u1:closed-tab")
	s.AcquireViewerFor(hash, BackgroundViewer)
	s.activeEntry(hash).limits.viewedAt = time.Now().Add(-s.leaseTTL())
	s.AcquireViewerFor(hash, BackgroundViewer)
	s.ReleaseViewerFor(hash, BackgroundViewer)
	wantInForce(t, s, hash, "the tab went silent", 100, 50)
	r := &trackingReader{streamer: s, hash: hash}
	r.bumpAccess()
	s.ReleaseViewerFor(hash, BackgroundViewer)
	wantInForce(t, s, hash, "it reads again", 0, 50)
	s.gcTick(time.Now().Add(activeReadGuard))
	wantInForce(t, s, hash, "a pause", 0, 50)
}

func TestLimitsWiredOrChangedWhileRunning(t *testing.T) {
	s := ctlStreamer(t, Config{})
	tor := ctlAdd(t, s, "early")
	s.ApplyTorrentLimits(tor.InfoHash()) // not wired yet: nothing to ask
	var asked atomic.Int64
	fail := false
	s.SetTorrentLimits(func(context.Context, string) (int64, int64, error) {
		asked.Add(1)
		if fail {
			return 0, 0, errors.New("database down")
		}
		return 1, 2, nil
	})
	if asked.Load() != 1 {
		t.Fatalf("a torrent already running was asked about %d times, want 1", asked.Load())
	}
	fail = true
	s.ApplyTorrentLimits(tor.InfoHash())
	s.ApplyTorrentLimits(metainfo.Hash{1}) // not running
	if asked.Load() != 2 {
		t.Fatalf("asked %d times, want 2", asked.Load())
	}
	if down, up := s.TorrentLimitsForTesting(tor.InfoHash()); down != 1 || up != 2 {
		t.Fatalf("limits = %d %d: a failed read must keep the ones in force", down, up)
	}
}

// limitedTorrent is a running torrent limited to 100 down and 50 up.
func limitedTorrent(t *testing.T) (*Streamer, metainfo.Hash) {
	t.Helper()
	s := ctlStreamer(t, Config{IdleTimeout: 24 * time.Hour})
	hash := ctlAdd(t, s, "watched").InfoHash()
	s.SetTorrentLimits(func(context.Context, string) (int64, int64, error) { return 100, 50, nil })
	return s, hash
}

func wantInForce(t *testing.T, s *Streamer, hash metainfo.Hash, when string, down, up int64) {
	t.Helper()
	if d, u := s.TorrentLimitsForTesting(hash); d != down || u != up {
		t.Errorf("%s: limits = %d %d, want %d %d", when, d, u, down, up)
	}
}

func TestDownloadLimitWaitsWhileSomebodyWatches(t *testing.T) {
	s, hash := limitedTorrent(t)
	wantInForce(t, s, hash, "nobody", 100, 50)
	s.AcquireViewerFor(hash, BackgroundViewer)
	wantInForce(t, s, hash, "a publication", 100, 50)
	s.AcquireViewerFor(hash, "u1:a")
	wantInForce(t, s, hash, "one viewer", 0, 50)
	s.AcquireViewerFor(hash, "u2:b")
	(&trackingReader{streamer: s, hash: hash}).bumpAccess()
	s.ReleaseViewerFor(hash, "u1:a")
	wantInForce(t, s, hash, "one of two left", 0, 50)
	s.ApplyTorrentLimits(hash)
	wantInForce(t, s, hash, "changed meanwhile", 0, 50)
	s.ReleaseViewerFor(hash, "u2:b")
	wantInForce(t, s, hash, "the last one left", 100, 50)
}

func TestDownloadLimitReturnsAfterASilentViewer(t *testing.T) {
	s, hash := limitedTorrent(t)
	// An external player takes no lease.
	(&trackingReader{streamer: s, hash: hash}).bumpAccess()
	wantInForce(t, s, hash, "a read", 0, 50)
	s.gcTick(time.Now())
	wantInForce(t, s, hash, "right after the read", 0, 50)
	s.gcTick(time.Now().Add(activeReadGuard))
	wantInForce(t, s, hash, "a while after the read", 100, 50)

	s.AcquireViewerFor(hash, "u1:closed-tab")
	s.gcTick(time.Now().Add(s.leaseTTL() - time.Minute))
	wantInForce(t, s, hash, "a paused player", 0, 50)
	s.gcTick(time.Now().Add(s.leaseTTL()))
	wantInForce(t, s, hash, "a lease that expired", 100, 50)
}

// A new limiter starts with a full bucket: applying again must not hand one out.
func TestLimiterSurvivesApplyingAgain(t *testing.T) {
	s := ctlStreamer(t, Config{})
	hash := ctlAdd(t, s, "again").InfoHash()
	limit := int64(1000)
	s.SetTorrentLimits(func(context.Context, string) (int64, int64, error) { return limit, limit, nil })
	before := s.activeEntry(hash).limits
	before.upTo.AllowN(time.Now(), before.upTo.Burst())
	s.ApplyTorrentLimits(hash)
	limit = 2000
	s.ApplyTorrentLimits(hash)
	after := s.activeEntry(hash).limits
	if after.downTo != before.downTo || after.upTo != before.upTo || after.upTo.Tokens() > 1<<16 {
		t.Errorf("the limiter was replaced, %f tokens", after.upTo.Tokens())
	}
	wantInForce(t, s, hash, "after the change", 2000, 2000)
}

// A slow read must neither hold back other torrents nor undo a newer one.
func TestStaleLimitReadIsDiscarded(t *testing.T) {
	s := ctlStreamer(t, Config{})
	hash, other := ctlAdd(t, s, "slow").InfoHash(), ctlAdd(t, s, "other").InfoHash()
	entered, finish := make(chan struct{}), make(chan struct{})
	var reads atomic.Int64
	s.SetTorrentLimits(func(_ context.Context, h string) (int64, int64, error) {
		if h != hash.HexString() {
			return 7, 7, nil
		}
		if reads.Add(1) == 2 {
			close(entered)
			<-finish
			return 1, 1, nil
		}
		return 2, 2, nil
	})
	done := make(chan struct{})
	go func() { s.ApplyTorrentLimits(hash); close(done) }()
	<-entered
	s.ApplyTorrentLimits(other)
	s.ApplyTorrentLimits(hash)
	close(finish)
	<-done
	wantInForce(t, s, hash, "after the stale read", 2, 2)
	wantInForce(t, s, other, "the other torrent", 7, 7)
}

func TestTorrentLimiter(t *testing.T) {
	if torrentLimiter(nil, 0) != nil {
		t.Error("0 is no limit")
	}
	if l := torrentLimiter(nil, 1000); l.Limit() != 1000 || l.Burst() != rateBurst(1000) {
		t.Errorf("limit %v burst %d", l.Limit(), l.Burst())
	}
	(*Streamer)(nil).ApplyAllTorrentLimits()
}
