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

func TestTorrentLimiter(t *testing.T) {
	if torrentLimiter(0) != nil {
		t.Error("0 is no limit")
	}
	// anacrolix needs the burst to hold a whole 16 KiB chunk.
	if l := torrentLimiter(1000); l.Limit() != 1000 || l.Burst() < 16<<10 {
		t.Errorf("limit %v burst %d", l.Limit(), l.Burst())
	}
}
