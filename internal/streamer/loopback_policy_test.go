package streamer

import (
	"errors"
	"net/url"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
)

func TestLoopbackSeedPolicyConflict(t *testing.T) {
	for _, replace := range []bool{false, true} {
		s, h := loopbackTorrent(t)
		if err := s.EditTrackers(h, [][]string{{publicURL}}, false); err != nil {
			t.Fatal(err)
		}
		release, err := s.ServeLoopback(h, 0)
		if err != nil {
			t.Fatal(err)
		}
		release()
		if replace {
			if err := s.EditTrackers(h, [][]string{{"https://other.invalid"}}, true); err != nil {
				t.Fatal(err)
			}
		}
		err = s.SaveSeedTrackers([]string{"public.invalid"}, func() error {
			t.Fatal("persisted an unsafe policy")
			return nil
		})
		if !errors.Is(err, ErrLoopbackServed) {
			t.Fatalf("seed policy conflict: %v", err)
		}
		if !s.ProtectedMagnet("magnet:?tr="+configuredURL) || s.ProtectedMagnet("magnet:?tr="+publicURL) {
			t.Errorf("unsafe seed policy installed, replacement %t", replace)
		}
	}
}

func TestLoopbackPolicyRemembersProtection(t *testing.T) {
	s, h := loopbackTorrent(t)
	if err := s.EditTrackers(h, [][]string{{publicURL}}, false); err != nil {
		t.Fatal(err)
	}
	s.SetSeedTrackers([]string{"public.invalid"})
	assertProtected(t, s, h)
	s.SetSeedTrackers(nil)
	if err := s.EditTrackers(h, [][]string{{"https://other.invalid"}}, true); err != nil {
		t.Fatal(err)
	}
	assertProtected(t, s, h)
}

func TestLoopbackFallbacks(t *testing.T) {
	s, h := loopbackTorrent(t)
	release, err := s.ServeLoopback(h, 0)
	if err != nil {
		t.Fatal(err)
	}
	release()
	u, err := url.Parse(publicTrackers[0][0])
	if err != nil {
		t.Fatal(err)
	}
	s.SetSeedTrackers([]string{u.Hostname()})
	tor, _ := s.client.Torrent(h)
	if _, err := s.finishAdd(t.Context(), tor, nil); err != nil {
		t.Fatal(err)
	}
	if len(announcesOf(tor)) != len(publicTrackers)-1 {
		t.Errorf("expected other public fallback tiers to remain, got %d", len(announcesOf(tor)))
	}
	if matchesSeedTracker(announcesOf(tor), []string{u.Hostname()}) {
		t.Error("added a protected fallback to a previously served handle")
	}
}

func TestLoopbackSeedPolicyPersistenceFailure(t *testing.T) {
	s, h := loopbackTorrent(t)
	if err := s.EditTrackers(h, [][]string{{publicURL}}, false); err != nil {
		t.Fatal(err)
	}
	failed := errors.New("write failed")
	err := s.SaveSeedTrackers([]string{"public.invalid"}, func() error { return failed })
	if !errors.Is(err, failed) || s.ProtectedTorrent(h) || !s.ProtectedMagnet("magnet:?tr="+configuredURL) {
		t.Errorf("failed save changed live protection, err %v", err)
	}
}

func TestLoopbackSeedPolicyConcurrent(t *testing.T) {
	s, h := loopbackTorrent(t)
	if err := s.EditTrackers(h, [][]string{{publicURL}}, false); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	changed := make(chan error, 1)
	go func() {
		<-start
		changed <- s.SaveSeedTrackers([]string{" public.INVALID "}, func() error { return nil })
	}()
	close(start)
	release, serveErr := s.ServeLoopback(h, 0)
	if release != nil {
		release()
	}
	changeErr := <-changed
	if changeErr == nil && errors.Is(serveErr, ErrProtectedTorrent) {
		return
	}
	if serveErr == nil && errors.Is(changeErr, ErrLoopbackServed) {
		return
	}
	t.Fatalf("expected exactly one winner, serve %v, save %v", serveErr, changeErr)
}

func attachLoopbackTracker(t *testing.T, s *Streamer, h metainfo.Hash, source string) string {
	t.Helper()
	tor, _ := s.client.Torrent(h)
	host := "public.invalid"
	spec := buildMultiPieceSpec(t, []byte("x"), ctlPiece)
	switch source {
	case "spec":
		spec.Trackers = [][]string{{publicURL}}
		if _, _, err := s.addSpec(spec); err != nil {
			t.Fatal(err)
		}
	case "rpc":
		if err := s.EditTrackers(h, [][]string{{publicURL}}, false); err != nil {
			t.Fatal(err)
		}
	case "fallback":
		s.addFallbacks(tor)
		u, err := url.Parse(publicTrackers[0][0])
		if err != nil {
			t.Fatal(err)
		}
		host = u.Hostname()
	}

	return host
}

func TestLoopbackSeedPolicyAfterDrop(t *testing.T) {
	for _, source := range []string{"spec", "rpc", "fallback"} {
		t.Run(source, func(t *testing.T) {
			s, h := loopbackTorrent(t)
			host := attachLoopbackTracker(t, s, h, source)
			tor, _ := s.client.Torrent(h)
			spec := buildMultiPieceSpec(t, []byte("x"), ctlPiece)
			tor.Drop()
			spec.Trackers = [][]string{{"https://other.invalid/announce"}}
			if _, fresh, err := s.addSpec(spec); err != nil || !fresh {
				t.Fatalf("reopen: fresh=%t err=%v", fresh, err)
			}
			release, err := s.ServeLoopback(h, 0)
			if err != nil {
				t.Fatal(err)
			}
			release()
			if err := s.SaveSeedTrackers([]string{host}, nil); !errors.Is(err, ErrLoopbackServed) {
				t.Fatalf("forgot %s after drop and reopen without tracker replacement: %v", host, err)
			}
		})
	}
}

func TestLoopbackTrackerHistoryDeduplicatesHosts(t *testing.T) {
	s, h := loopbackTorrent(t)
	for range 2 {
		s.rememberTrackerHosts(h, publicTrackers)
		s.rememberTrackerHosts(h, [][]string{{"https://PUBLIC.invalid.:443/a?x=1", publicURL, "http://%"}})
	}
	history := s.trackerHistory[h]
	if history.fallbacks == 0 || len(history.other) != 1 || !history.matches([]string{"public.invalid"}, 0) {
		t.Fatal("history must retain only canonical, distinct hosts and the fallback bitset")
	}
	s.rememberProtected(h)
	if _, ok := s.trackerHistory[h]; ok {
		t.Fatal("permanent protection should release host history")
	}
}
