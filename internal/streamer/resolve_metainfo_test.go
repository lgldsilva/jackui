package streamer

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

// metadataPeer runs a client that knows the torrent's info (and no data):
// enough to answer a metadata exchange. It returns the torrent and the
// magnet that points at the peer.
func metadataPeer(t *testing.T, name string) (metainfo.MetaInfo, string) {
	t.Helper()
	piece := make([]byte, 1<<14)
	h := metainfo.HashBytes(piece)
	info := metainfo.Info{Name: name, PieceLength: 1 << 14, Length: 1 << 14, Pieces: h[:]}
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{InfoBytes: infoBytes}
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir = t.TempDir()
	cfg.NoDHT, cfg.DisableTrackers, cfg.DisableUTP, cfg.DisableIPv6 = true, true, true, true
	cfg.SetListenAddr("127.0.0.1:0")
	// It has no data and wants none: without this it would refuse every conn.
	cfg.AlwaysWantConns = true
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cl.Close() })
	if _, err := cl.AddTorrent(&mi); err != nil {
		t.Fatal(err)
	}
	magnet := fmt.Sprintf("magnet:?xt=urn:btih:%s&x.pe=127.0.0.1:%d", mi.HashInfoBytes().HexString(), cl.LocalPort())
	return mi, magnet
}

func resolveStreamer(t *testing.T) *Streamer {
	t.Helper()
	s, err := newTestStreamer(t, Config{DataDir: t.TempDir(), MetadataWait: 20 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// A torrent the node never had: its metainfo is fetched from a peer into
// the node's .metainfo cache and the handle is released at once, so the
// node keeps nothing active and asked for no content.
func TestResolveMetainfoFetchesAndReleases(t *testing.T) {
	s := resolveStreamer(t)
	mi, magnet := metadataPeer(t, "fresh.bin")
	h, err := s.ResolveMetainfo(context.Background(), magnet)
	if err != nil {
		t.Fatal(err)
	}
	if h != mi.HashInfoBytes() {
		t.Fatalf("hash %s, want %s", h.HexString(), mi.HashInfoBytes().HexString())
	}
	if _, err := os.Stat(s.metainfoPath(h)); err != nil {
		t.Fatalf("metainfo not cached: %v", err)
	}
	if n := len(s.client.Torrents()); n != 0 {
		t.Fatalf("client still holds %d torrent(s) after a metadata-only resolve", n)
	}
	s.mu.Lock()
	_, active := s.active[h]
	s.mu.Unlock()
	if active {
		t.Fatal("the resolve left the torrent registered as active")
	}
}

// A cached metainfo answers without touching the client.
func TestResolveMetainfoUsesTheCache(t *testing.T) {
	s := resolveStreamer(t)
	mi, magnet := metadataPeer(t, "cached.bin")
	f, err := os.Create(s.metainfoPath(mi.HashInfoBytes()))
	if err != nil {
		t.Fatal(err)
	}
	if err := mi.Write(f); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if _, err := s.ResolveMetainfo(context.Background(), magnet+"&x.pe=127.0.0.1:1"); err != nil {
		t.Fatal(err)
	}
	if n := len(s.client.Torrents()); n != 0 {
		t.Fatalf("a cached resolve added %d torrent(s)", n)
	}
}

// A torrent already active (someone is watching it) stays active.
func TestResolveMetainfoLeavesAnActiveTorrent(t *testing.T) {
	s := resolveStreamer(t)
	mi, magnet := metadataPeer(t, "watched.bin")
	if _, err := s.Add(context.Background(), magnet); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(s.metainfoPath(mi.HashInfoBytes())); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveMetainfo(context.Background(), magnet); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	_, active := s.active[mi.HashInfoBytes()]
	s.mu.Unlock()
	if !active {
		t.Fatal("the resolve dropped a torrent that was already active")
	}
}

func TestResolveMetainfoRefusesWhatIsNotAMagnet(t *testing.T) {
	s := resolveStreamer(t)
	for _, src := range []string{"", "https://tracker.example/file.torrent", "magnet:?dn=no-hash"} {
		if _, err := s.ResolveMetainfo(context.Background(), src); err == nil {
			t.Errorf("ResolveMetainfo(%q) succeeded", src)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := s.ResolveMetainfo(ctx, deadMagnet); err == nil {
		t.Fatal("an unreachable magnet resolved")
	}
	if n := len(s.client.Torrents()); n != 0 {
		t.Fatalf("a failed resolve left %d torrent(s)", n)
	}
}

// Pause registration after the preview has published its entry. A player can
// finish its Add before the preview finishes its own database work.
func TestResolveMetainfoKeepsConcurrentPlayback(t *testing.T) {
	s := resolveStreamer(t)
	mi, magnet := metadataPeer(t, "playing.bin")
	entered, resume := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s.SetTorrentLimits(func(context.Context, string) (int64, int64, error) {
		select {
		case <-entered:
		default:
			close(entered)
			select {
			case <-resume:
			case <-ctx.Done():
			}
		}
		return 0, 0, nil
	})
	done := make(chan error, 1)
	go func() {
		_, err := s.ResolveMetainfo(ctx, magnet)
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("preview returned before registration: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	_, err := s.Add(ctx, magnet)
	close(resume)
	if previewErr := <-done; previewErr != nil || err != nil {
		t.Fatalf("preview: %v, playback: %v", previewErr, err)
	}
	h := mi.HashInfoBytes()
	s.mu.Lock()
	e := s.active[h]
	s.mu.Unlock()
	if handle, ok := s.client.Torrent(h); !ok || e == nil || e.t != handle {
		t.Fatal("the preview dropped the player's handle")
	}
}

func TestResolveMetainfoSharesPreviewUntilLastRelease(t *testing.T) {
	s := resolveStreamer(t)
	mi, magnet := metadataPeer(t, "shared.bin")
	first, err := s.addMagnet(magnet, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.addMagnet(magnet, nil)
	if err != nil || first != second {
		t.Fatalf("expected one shared preview handle, err=%v", err)
	}
	if _, err := s.finishOpen(t.Context(), first, nil, true); err != nil {
		t.Fatal(err)
	}
	s.releaseResolved(first)
	if _, ok := s.client.Torrent(mi.HashInfoBytes()); !ok {
		t.Fatal("first release dropped a shared preview")
	}
	if _, err := s.finishOpen(t.Context(), second, nil, true); err != nil {
		t.Fatal(err)
	}
	s.releaseResolved(second)
	if _, ok := s.client.Torrent(mi.HashInfoBytes()); ok {
		t.Fatal("last preview did not release the handle")
	}
}

func TestResolveMetainfoWithoutClient(t *testing.T) {
	if _, err := NewForTesting().ResolveMetainfo(t.Context(), deadMagnet); err == nil {
		t.Fatal("a cold resolve needs a client")
	}
}

// Model an Add that has acquired the handle but has not entered finishAdd
// yet. The preview's cancellation must not drop it in that interval.
func TestResolveMetainfoCancellationDuringForegroundOpen(t *testing.T) {
	s := resolveStreamer(t)
	preview, err := s.addMagnet(deadMagnet, nil)
	if err != nil {
		t.Fatal(err)
	}
	player, err := s.addMagnet(deadMagnet, nil)
	if err != nil || player != preview {
		t.Fatalf("expected the player to reuse the preview's handle, err=%v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.finishOpen(ctx, preview, nil, true); err == nil {
		t.Fatal("expected canceled preview")
	}
	if handle, ok := s.client.Torrent(player.InfoHash()); !ok || handle != player {
		t.Fatal("canceled preview dropped the player's pending handle")
	}
	if _, err := s.finishAdd(ctx, player, nil); err == nil {
		t.Fatal("expected canceled player")
	}
	if n := len(s.client.Torrents()); n != 0 {
		t.Fatalf("both adds canceled but %d handle(s) remain", n)
	}
}
