package streamer

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

const portableTracker = "https://tracker.example/announce?passkey=PK"

func portableTestMetainfo(t *testing.T) *metainfo.MetaInfo {
	t.Helper()
	piece := metainfo.HashBytes([]byte("zzzz"))
	infoBytes, err := bencode.Marshal(metainfo.Info{
		Name: "Fav Movie.mkv", PieceLength: 1 << 14, Pieces: piece[:], Length: 4,
	})
	if err != nil {
		t.Fatalf("bencode.Marshal: %v", err)
	}
	return &metainfo.MetaInfo{InfoBytes: infoBytes, Announce: portableTracker}
}

// torrentServer serves mi as a .torrent and is trusted as "Jackett" so the
// SSRF guard lets the loopback fetch through.
func torrentServer(t *testing.T, s *Streamer, mi *metainfo.MetaInfo) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = mi.Write(w)
	}))
	t.Cleanup(srv.Close)
	s.UpdateJackett(srv.URL, "KEY")
	return srv.URL + "/dl/indexer/?path=X"
}

func assertPortableMagnet(t *testing.T, got string, h metainfo.Hash) {
	t.Helper()
	m, err := metainfo.ParseMagnetUri(got)
	if err != nil {
		t.Fatalf("not a magnet: %q (%v)", got, err)
	}
	if m.InfoHash != h {
		t.Errorf("hash = %s, want %s", m.InfoHash.HexString(), h.HexString())
	}
	if m.DisplayName != "Fav Movie.mkv" {
		t.Errorf("dn = %q, want the torrent name", m.DisplayName)
	}
	if len(m.Trackers) != 1 || m.Trackers[0] != portableTracker {
		t.Errorf("trackers = %v, want the .torrent's announce list", m.Trackers)
	}
}

func TestPortableSource_MagnetUnchanged(t *testing.T) {
	const mag = "magnet:?xt=urn:btih:4731075e3b9da69d934513db47e767c940ac3872"
	got, err := NewForTesting().PortableSource(context.Background(), " "+mag, "")
	if err != nil || got != mag {
		t.Errorf("got %q, %v; want the magnet unchanged", got, err)
	}
}

func TestPortableSource_FetchesLinkIntoMagnetWithTrackers(t *testing.T) {
	s := NewForTesting()
	mi := portableTestMetainfo(t)
	link := torrentServer(t, s, mi)

	got, err := s.PortableSource(context.Background(), link, strings.ToUpper(mi.HashInfoBytes().HexString()))
	if err != nil {
		t.Fatalf("PortableSource: %v", err)
	}
	assertPortableMagnet(t, got, mi.HashInfoBytes())
}

func TestPortableSource_RefusesAnotherTorrent(t *testing.T) {
	s := NewForTesting()
	link := torrentServer(t, s, portableTestMetainfo(t))

	_, err := s.PortableSource(context.Background(), link, strings.Repeat("a", 40))
	if !errors.Is(err, ErrSourceMismatch) {
		t.Errorf("err = %v, want ErrSourceMismatch", err)
	}
}

// The node's metainfo cache answers without touching the (dead) link.
func TestPortableSource_CacheFirst(t *testing.T) {
	dir := t.TempDir()
	s, err := newTestStreamer(t, Config{DataDir: dir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()
	mi := portableTestMetainfo(t)
	h := mi.HashInfoBytes()
	f, err := os.Create(filepath.Join(dir, ".metainfo", h.HexString()+".torrent"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := mi.Write(f); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = f.Close()

	got, err := s.PortableSource(context.Background(), "http://"+closedAddr(t)+"/dl/x", h.HexString())
	if err != nil {
		t.Fatalf("PortableSource: %v", err)
	}
	assertPortableMagnet(t, got, h)
}

func TestPortableSource_RedirectToMagnet(t *testing.T) {
	const hash = "4731075e3b9da69d934513db47e767c940ac3872"
	const mag = "magnet:?xt=urn:btih:" + hash + "&dn=X"
	s := NewForTesting()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, mag, http.StatusFound)
	}))
	defer srv.Close()
	s.UpdateJackett(srv.URL, "KEY")

	got, err := s.PortableSource(context.Background(), srv.URL+"/dl/x", hash)
	if err != nil || got != mag {
		t.Errorf("got %q, %v; want the redirect magnet", got, err)
	}
	if _, err := s.PortableSource(context.Background(), srv.URL+"/dl/x", strings.Repeat("b", 40)); !errors.Is(err, ErrSourceMismatch) {
		t.Errorf("mismatched redirect: err = %v, want ErrSourceMismatch", err)
	}
}

func TestPortableSource_DeadLinkFails(t *testing.T) {
	_, err := NewForTesting().PortableSource(context.Background(), "http://"+closedAddr(t)+"/dl/x", "")
	if !errors.Is(err, ErrTorrentFetch) {
		t.Errorf("err = %v, want ErrTorrentFetch", err)
	}
}

func TestIsHTTPSource(t *testing.T) {
	for src, want := range map[string]bool{
		"http://jackett:9117/dl/x": true, " HTTPS://a/b": true,
		"magnet:?xt=urn:btih:x": false, "": false, "ftp://x": false,
	} {
		if got := IsHTTPSource(src); got != want {
			t.Errorf("IsHTTPSource(%q) = %v, want %v", src, got, want)
		}
	}
}

func closedAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}
