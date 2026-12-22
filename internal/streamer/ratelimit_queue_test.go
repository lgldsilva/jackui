package streamer

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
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

// loopbackConfig is a client that only talks to the loopback interface.
func loopbackConfig(dir string) *torrent.ClientConfig {
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir, cfg.Seed = dir, true
	cfg.NoDHT, cfg.DisableTrackers, cfg.DisableUTP, cfg.NoDefaultPortForwarding = true, true, true, true
	cfg.ListenHost, cfg.ListenPort = torrent.LoopbackListenHost, 0
	return cfg
}

// loopbackPayload writes a file of n bytes into dir and returns its metainfo.
func loopbackPayload(t *testing.T, dir string, n int) *metainfo.MetaInfo {
	t.Helper()
	const piece = 1 << 20
	data := bytes.Repeat([]byte("jackui!!"), n/8)
	if err := os.WriteFile(filepath.Join(dir, "payload.bin"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	private := true
	info := metainfo.Info{Name: "payload.bin", Length: int64(n), PieceLength: piece, Private: &private}
	for off := 0; off < n; off += piece {
		h := metainfo.HashBytes(data[off:min(off+piece, n)])
		info.Pieces = append(info.Pieces, h[:]...)
	}
	raw, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	return &metainfo.MetaInfo{InfoBytes: raw}
}

func loopbackClient(t *testing.T, cfg *torrent.ClientConfig) *torrent.Client {
	t.Helper()
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cl.Close() })
	return cl
}

// limitedStreamer runs on the given client, with the limiters New gives it.
func limitedStreamer(t *testing.T, cfg *torrent.ClientConfig, down, up int64) *Streamer {
	t.Helper()
	s := NewForTesting()
	s.dlLimiter, s.upLimiter = newRateLimiters(cfg, down, up)
	s.client = loopbackClient(t, cfg)
	return s
}

const uploadPayload = 48 << 20

// leech starts a second client that fetches s's payload in 256 KiB requests,
// and waits until the first one was answered: more are queued behind it.
func leech(t *testing.T, up int64) (*Streamer, *torrent.Torrent, func() int64) {
	t.Helper()
	dir, leechDir := t.TempDir(), t.TempDir()
	mi := loopbackPayload(t, dir, uploadPayload)
	s := limitedStreamer(t, loopbackConfig(dir), 0, up)
	seed, err := s.client.AddTorrent(mi)
	if err != nil {
		t.Fatal(err)
	}
	if err := seed.VerifyDataContext(t.Context()); err != nil || seed.BytesMissing() != 0 {
		t.Fatalf("the seeder misses %d bytes, %v", seed.BytesMissing(), err)
	}
	s.active[seed.InfoHash()] = &entry{t: seed, lastAccess: time.Now()}
	cfg := loopbackConfig(leechDir)
	cfg.DefaultStorage = storage.NewMMap(leechDir)
	tor, _ := loopbackClient(t, cfg).AddTorrentOpt(torrent.AddTorrentOpts{
		InfoHash: mi.HashInfoBytes(), InfoBytes: mi.InfoBytes, ChunkSize: 256 << 10})
	sent := func() int64 {
		st := seed.Stats()
		return st.BytesWrittenData.Int64()
	}
	tor.DownloadAll()
	tor.AddClientPeer(s.client)
	for deadline := time.Now().Add(20 * time.Second); sent() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("nothing was sent")
		}
	}
	return s, tor, sent
}

// wantUploadLimited checks that the limit, just set, holds (at most the bucket
// goes out on top of it) and that lifting it lets the rest through.
func wantUploadLimited(t *testing.T, tor *torrent.Torrent, sent func() int64, lift func()) {
	t.Helper()
	const window = 4 * time.Second
	at := sent()
	time.Sleep(window)
	if got, most := sent()-at, int64(uploadLimit*4+minRateBurst+(512<<10)); got < uploadLimit || got > most {
		t.Errorf("sent %d KiB in %s, want %d to %d", got>>10, window, uploadLimit>>10, most>>10)
	}
	lift()
	select {
	case <-tor.Complete().On():
	case <-time.After(30 * time.Second):
		t.Fatalf("stuck with %d bytes missing", tor.BytesMissing())
	}
}

const uploadLimit = 512 << 10

// Requests accepted under the old limit are answered under a lower one.
func TestLoweringTheUploadLimitKeepsQueuedRequests(t *testing.T) {
	for name, before := range map[string]int64{"unlimited": 0, "higher limit": 4 << 20} {
		t.Run(name, func(t *testing.T) {
			s, tor, sent := leech(t, before)
			s.SetRateLimits(0, uploadLimit)
			wantUploadLimited(t, tor, sent, func() { s.SetRateLimits(0, 0) })
		})
	}
}

// The same for the torrent's own limit, however it arrives. A torrent resumed at
// boot serves requests before the limits are wired.
func TestTorrentUploadLimitKeepsQueuedRequests(t *testing.T) {
	for name, before := range map[string][]int64{"wired later": nil, "set": {0}, "lowered": {4 << 20}} {
		t.Run(name, func(t *testing.T) {
			s, tor, sent := leech(t, 0)
			var limit atomic.Int64
			source := func(context.Context, string) (int64, int64, error) { return 0, limit.Load(), nil }
			for _, l := range before {
				limit.Store(l)
				s.SetTorrentLimits(source)
			}
			limit.Store(uploadLimit)
			if before == nil {
				s.SetTorrentLimits(source)
			} else {
				s.ApplyAllTorrentLimits()
			}
			wantUploadLimited(t, tor, sent, func() { limit.Store(0); s.ApplyAllTorrentLimits() })
		})
	}
}

// fullBody answers a read in full, after the limit was lowered under it.
type fullBody struct {
	r     io.Reader
	lower func()
}

func (b fullBody) Read(p []byte) (int, error) {
	b.lower()
	return io.ReadFull(b.r, p)
}
func (fullBody) Close() error { return nil }

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLoweringTheDownloadLimitDuringARead(t *testing.T) {
	src, dir := t.TempDir(), t.TempDir()
	mi := loopbackPayload(t, src, 2<<20)
	data, err := os.ReadFile(filepath.Join(src, "payload.bin"))
	if err != nil {
		t.Fatal(err)
	}
	// The first piece is on disk: only a request for a part of the file is read
	// in large steps.
	if err := os.WriteFile(filepath.Join(dir, "payload.bin"), append(bytes.Clone(data[:1<<20]), make([]byte, 1<<20)...), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := loopbackConfig(dir)
	cfg.DefaultStorage = storage.NewMMap(dir)
	var s *Streamer
	cfg.WebTransport = roundTrip(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
		resp := w.Result()
		resp.Body = fullBody{r: resp.Body, lower: func() { s.SetRateLimits(256<<10, 0) }}
		return resp, nil
	})
	s = limitedStreamer(t, cfg, 4<<20, 0)
	tor, err := s.client.AddTorrent(mi)
	if err != nil {
		t.Fatal(err)
	}
	if err := tor.VerifyDataContext(t.Context()); err != nil || tor.BytesMissing() != 1<<20 {
		t.Fatalf("%d bytes missing, %v", tor.BytesMissing(), err)
	}
	tor.AddWebSeeds([]string{"http://127.0.0.1:1/payload.bin"})
	tor.DownloadAll()
	select {
	case <-tor.Complete().On():
	case <-time.After(30 * time.Second):
		t.Fatalf("stuck with %d bytes missing", tor.BytesMissing())
	}
}

// seeder returns a client that has the 4 MiB of a torrent.
func seeder(t *testing.T) (*torrent.Client, *metainfo.MetaInfo) {
	t.Helper()
	dir := t.TempDir()
	mi := loopbackPayload(t, dir, 4<<20)
	seed := loopbackClient(t, loopbackConfig(dir))
	if tor, err := seed.AddTorrent(mi); err != nil {
		t.Fatal(err)
	} else if err := tor.VerifyDataContext(t.Context()); err != nil || tor.BytesMissing() != 0 {
		t.Fatalf("the seeder misses %d bytes, %v", tor.BytesMissing(), err)
	}
	return seed, mi
}
