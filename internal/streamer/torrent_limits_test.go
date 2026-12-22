package streamer

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

const limitedSize = 384 << 10

// limitedSwarm is a loopback seeder of one 384 KiB file and the metainfo of it.
func limitedSwarm(t *testing.T) (*torrent.Client, *metainfo.MetaInfo) {
	t.Helper()
	dir, data := t.TempDir(), bytes.Repeat([]byte("jackui!!"), limitedSize/8)
	if err := os.WriteFile(filepath.Join(dir, "limited.bin"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	private := true
	info := metainfo.Info{Name: "limited.bin", Length: limitedSize, PieceLength: ctlPiece, Private: &private}
	for off := 0; off < len(data); off += ctlPiece {
		h := metainfo.HashBytes(data[off : off+ctlPiece])
		info.Pieces = append(info.Pieces, h[:]...)
	}
	raw, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir, cfg.Seed = dir, true
	cfg.NoDHT, cfg.DisableTrackers, cfg.DisableUTP, cfg.NoDefaultPortForwarding = true, true, true, true
	cfg.ListenHost, cfg.ListenPort = torrent.LoopbackListenHost, 0
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cl.Close() })
	mi := &metainfo.MetaInfo{InfoBytes: raw}
	tor, err := cl.AddTorrent(mi)
	if err != nil {
		t.Fatal(err)
	}
	if err := tor.VerifyDataContext(t.Context()); err != nil || tor.BytesCompleted() != limitedSize {
		t.Fatalf("the seeder has %d bytes, %v", tor.BytesCompleted(), err)
	}
	return cl, mi
}

// fetch downloads the file through a new streamer, the way a restart would
// start it, and returns how long it took. wire runs before the add.
func fetch(t *testing.T, seed *torrent.Client, mi *metainfo.MetaInfo, wire func(*Streamer)) time.Duration {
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
	tor, _ := s.client.Torrent(mi.HashInfoBytes())
	start := time.Now()
	tor.DownloadAll()
	tor.AddClientPeer(seed)
	select {
	case <-tor.Complete().On():
	case <-time.After(60 * time.Second):
		t.Fatalf("stuck at %d bytes", tor.BytesCompleted())
	}
	return time.Since(start)
}

// 384 KiB at 128 KiB/s with a 64 KiB burst take 2.5 s.
func TestStoredLimitSlowsTheTorrentFromItsStart(t *testing.T) {
	seed, mi := limitedSwarm(t)
	limited := fetch(t, seed, mi, func(s *Streamer) {
		s.SetTorrentLimits(func(_ context.Context, hash string) (int64, int64, error) {
			if hash != mi.HashInfoBytes().HexString() {
				t.Errorf("asked for %s", hash)
			}
			return 128 << 10, 0, nil
		})
	})
	if limited < 2*time.Second {
		t.Errorf("a limited torrent took %s", limited)
	}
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
	s := ctlStreamer(t, Config{})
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
	s.restoreLimits(time.Now())
	wantInForce(t, s, hash, "right after the read", 0, 50)
	s.restoreLimits(time.Now().Add(activeReadGuard))
	wantInForce(t, s, hash, "a while after the read", 100, 50)

	s.AcquireViewerFor(hash, "u1:closed-tab")
	s.restoreLimits(time.Now().Add(s.leaseTTL() - time.Minute))
	wantInForce(t, s, hash, "a paused player", 0, 50)
	s.restoreLimits(time.Now().Add(s.leaseTTL()))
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
