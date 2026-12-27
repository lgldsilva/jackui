package streamer

import (
	"errors"
	"strings"
	"testing"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

const (
	protectedURL  = "https://tracker.amigos-share.club/announce"
	configuredURL = "https://tracker.seed.invalid/announce"
	publicURL     = "https://public.invalid/announce"
)

func loopbackTorrent(t *testing.T) (*Streamer, metainfo.Hash) {
	t.Helper()
	s := ctlStreamer(t, Config{})
	s.SetSeedTrackers([]string{"seed.invalid"})
	spec := buildMultiPieceSpec(t, []byte("x"), ctlPiece)
	tor, _, err := s.addSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	return s, tor.InfoHash()
}

func assertProtected(t *testing.T, s *Streamer, h metainfo.Hash) {
	t.Helper()
	if !s.ProtectedTorrent(h) {
		t.Error("protected torrent was not identified")
	}
	if release, err := s.ServeLoopback(h, 0); !errors.Is(err, ErrProtectedTorrent) || release != nil {
		t.Errorf("expected refusal before offering any piece, got %v", err)
	}
}

func TestLoopbackRefusesProtected(t *testing.T) {
	t.Run("private flag", func(t *testing.T) {
		s := ctlStreamer(t, Config{})
		tor := ctlAdd(t, s, "private")
		assertProtected(t, s, tor.InfoHash())
	})
	for _, raw := range []string{protectedURL, configuredURL} {
		t.Run(raw, func(t *testing.T) {
			s, h := loopbackTorrent(t)
			if err := s.EditTrackers(h, [][]string{{raw}}, false); err != nil {
				t.Fatal(err)
			}
			assertProtected(t, s, h)
			// A removed tracker can still send its deferred stopped announce.
			if err := s.EditTrackers(h, [][]string{{publicURL}}, true); err != nil {
				t.Fatal(err)
			}
			assertProtected(t, s, h)
		})
		t.Run("cache "+raw, func(t *testing.T) {
			s, h := loopbackTorrent(t)
			s.metainfoDir = t.TempDir()
			writeCachedMetainfo(t, s.metainfoDir, h, []string{raw})
			assertProtected(t, s, h)
		})
	}
}

func TestLoopbackRefusesV2OnlyTrackerMerge(t *testing.T) {
	s, h := loopbackTorrent(t)
	release, err := s.ServeLoopback(h, 0)
	if err != nil {
		t.Fatal(err)
	}
	release()
	// The engine resolves a v2 magnet by its truncated hash even when
	// spec.InfoHash (the v1 hash) is absent.
	spec := &torrent.TorrentSpec{Trackers: [][]string{{protectedURL}}}
	spec.InfoHashV2.Ok = true
	copy(spec.InfoHashV2.Value[:], h[:])
	if _, _, err := s.addSpec(spec); !errors.Is(err, ErrLoopbackServed) {
		t.Fatalf("v2 merge got %v", err)
	}
}

func TestLoopbackPublicAndReopen(t *testing.T) {
	s, h := loopbackTorrent(t)
	release, err := s.ServeLoopback(h, 0)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.ServeLoopback(h, 0)
	if err != nil {
		t.Fatal(err)
	}
	release()
	release()
	if err := s.EditTrackers(h, [][]string{{publicURL}}, true); err != nil {
		t.Fatal(err)
	}
	tor, _ := s.client.Torrent(h)
	mi := tor.Metainfo()
	mi.AnnounceList = [][]string{{protectedURL}}
	if err := s.mergeSourceMetainfo(tor, &mi); !errors.Is(err, ErrLoopbackServed) {
		t.Fatalf("source merge: %v", err)
	}
	tor.Drop()
	spec := torrent.TorrentSpecFromMetaInfo(&mi)
	if _, _, err := s.addSpec(spec); !errors.Is(err, ErrLoopbackServed) {
		t.Fatalf("protected reopen with one reader: %v", err)
	}
	second()
	if _, _, err := s.addSpec(spec); err != nil {
		t.Fatal(err)
	}
	assertProtected(t, s, h)
}

func TestLoopbackSourceMagnet(t *testing.T) {
	s, h := loopbackTorrent(t)
	prefix := "magnet:?xt=urn:btih:" + h.HexString() + "&tr="
	for _, junk := range []string{"\ufeff", "copy: ", " \ufeff extra "} {
		if !s.ProtectedMagnet(junk+prefix+protectedURL) || s.ProtectedMagnet(junk+prefix+publicURL) {
			t.Errorf("magnet prefix %q bypassed or overblocked tracker checks", junk)
		}
	}
	for _, raw := range []string{protectedURL, configuredURL, "https%3A%2F%2Famigos-share.club%2Fannounce"} {
		if !s.ProtectedMagnet(prefix + raw) {
			t.Error("missed protected source")
		}
	}
	for _, raw := range []string{"", prefix + publicURL, publicURL + "?tr=" + protectedURL, prefix + "https://notamigos-share.club/"} {
		if s.ProtectedMagnet(raw) {
			t.Error("blocked public source")
		}
	}
}

func TestLoopbackSeedSource(t *testing.T) {
	s, h := loopbackTorrent(t)
	s.SetSeeds(newSeedsForTest(t))
	for _, raw := range []string{protectedURL, publicURL} {
		if err := s.seeds.Add(t.Context(), h.HexString(), "\ufeffcopy: magnet:?xt=urn:btih:"+h.HexString()+"&tr="+raw, "pinned"); err != nil {
			t.Fatal(err)
		}
		release, err := s.ServeLoopback(h, 0)
		if raw == protectedURL {
			if !errors.Is(err, ErrProtectedTorrent) || release != nil {
				t.Fatalf("protected seed: %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		release()
	}
}

func TestLoopbackConcurrentTrackerEdit(t *testing.T) {
	s, h := loopbackTorrent(t)
	ready := make(chan struct{})
	edited := make(chan error, 1)
	go func() {
		<-ready
		edited <- s.EditTrackers(h, [][]string{{configuredURL}}, false)
	}()
	close(ready)
	release, serveErr := s.ServeLoopback(h, 0)
	if release != nil {
		release()
	}
	editErr := <-edited
	if serveErr == nil && errors.Is(editErr, ErrLoopbackServed) {
		return
	}
	if editErr == nil && errors.Is(serveErr, ErrProtectedTorrent) {
		return
	}
	t.Fatalf("exactly one operation must win: loopback %v, edit %v", serveErr, editErr)
}

func TestLoopbackInactive(t *testing.T) {
	for _, s := range []*Streamer{NewForTesting(), ctlStreamer(t, Config{})} {
		var h metainfo.Hash
		if s.ProtectedTorrent(h) {
			t.Error("unknown torrent marked private")
		}
		if _, err := s.ServeLoopback(h, 0); !errors.Is(err, ErrTorrentNotActive) {
			t.Fatalf("ServeLoopback: %v", err)
		}
		if err := s.EditTrackers(h, [][]string{{publicURL}}, true); !errors.Is(err, ErrTorrentNotActive) {
			t.Fatalf("EditTrackers: %v", err)
		}
	}
}

func TestLoopbackHybridAliases(t *testing.T) {
	s := ctlStreamer(t, Config{})
	raw, err := bencode.Marshal(map[string]any{
		"name": "x", "piece length": ctlPiece, "length": 1, "pieces": make([]byte, 20), "meta version": 2,
		"file tree": map[string]any{"x": map[string]any{"": map[string]any{"length": 1, "pieces root": strings.Repeat("x", 32)}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	spec := torrent.TorrentSpecFromMetaInfo(&metainfo.MetaInfo{InfoBytes: raw})
	if _, _, err := s.addSpec(spec); err != nil {
		t.Fatal(err)
	}
	alias := *spec.InfoHashV2.Value.ToShort()
	release, err := s.ServeLoopback(alias, 0)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if err := s.EditTrackers(spec.InfoHash, [][]string{{protectedURL}}, false); !errors.Is(err, ErrLoopbackServed) {
		t.Fatalf("protected edit using v1 alias after loopback using v2: %v", err)
	}
}

func TestLoopbackRechecksRecordedMagnetsAfterPolicyChange(t *testing.T) {
	s, h := loopbackTorrent(t)
	prefix := "magnet:?xt=urn:btih:" + h.HexString() + "&tr="
	magnet := prefix + publicURL
	if s.ProtectedMagnet(magnet) {
		t.Fatal("initial policy must permit the recorded source")
	}
	s.SetSeedTrackers([]string{"public.invalid"})
	release, err := s.ServeLoopback(h, 0, prefix+"https://other.invalid/announce", magnet)
	if release != nil {
		release()
	}
	if !errors.Is(err, ErrProtectedTorrent) || release != nil {
		t.Fatalf("new policy must refuse the recorded source before loopback: %v", err)
	}
}
