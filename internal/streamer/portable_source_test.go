package streamer

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

// The live torrent and the cache are shared: somebody else's passkey may be in
// them. The favorite gets the trackers of its own link or keeps the link.
func TestPortableSource_NeverTakesTheTrackersOfAnotherAccount(t *testing.T) {
	const theirs = "https://tracker.example/0123456789abcdef/announce"
	public := publicTrackers[0][0]
	for name, tc := range map[string]struct {
		cached []string
		dead   bool
		want   []string // nil: the link is kept
	}{
		"the link answers":           {cached: []string{theirs, public}, want: []string{portableTracker}},
		"dead link, their tracker":   {cached: []string{theirs, public}, dead: true},
		"dead link, no tracker":      {dead: true},
		"dead link, public trackers": {cached: []string{public}, dead: true, want: []string{public}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s, err := newTestStreamer(t, Config{DataDir: dir})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			defer s.Close()
			mi := portableTestMetainfo(t)
			h := mi.HashInfoBytes()
			link := torrentServer(t, s, mi)
			if tc.dead {
				link = "http://" + closedAddr(t) + "/dl/x"
			}
			held := metainfo.MetaInfo{InfoBytes: mi.InfoBytes, AnnounceList: [][]string{tc.cached}}
			if err := s.writeCachedMetainfo(h, &held); err != nil {
				t.Fatalf("cache: %v", err)
			}

			got, err := s.PortableSource(context.Background(), link, h.HexString())
			if tc.want == nil {
				if err == nil {
					t.Fatalf("got %q, want the link kept", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("PortableSource: %v", err)
			}
			m, err := metainfo.ParseMagnetUri(got)
			if err != nil || m.InfoHash != h || !slices.Equal(m.Trackers, tc.want) {
				t.Errorf("got %q (%v), want trackers %q", got, err, tc.want)
			}
		})
	}
}

// The source of a torrent just added from a link costs no second fetch; an
// answer that got old does.
func TestPortableSource_RemembersTheLink(t *testing.T) {
	s := NewForTesting()
	mi := portableTestMetainfo(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_ = mi.Write(w)
	}))
	defer srv.Close()
	s.UpdateJackett(srv.URL, "KEY")
	link := srv.URL + "/dl/x"
	resolve := func(want int32) {
		t.Helper()
		got, err := s.PortableSource(context.Background(), link, mi.HashInfoBytes().HexString())
		if err != nil {
			t.Fatal(err)
		}
		assertPortableMagnet(t, got, mi.HashInfoBytes())
		if hits.Load() != want {
			t.Errorf("fetches = %d, want %d", hits.Load(), want)
		}
	}
	if _, err := s.fetchTorrentURL(context.Background(), link); err != nil { // the add
		t.Fatal(err)
	}
	resolve(1)
	s.links.held[link] = linkMagnet{s.links.held[link].magnet, time.Now().Add(-linkMagnetTTL)}
	resolve(2)
	for i := range 2 * linkMagnetMax {
		s.links.put(strconv.Itoa(i), "m")
	}
	if n := len(s.links.held); n > linkMagnetMax {
		t.Errorf("%d links held", n)
	}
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
