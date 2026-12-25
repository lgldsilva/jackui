package transcode

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type convertRig struct {
	t *testing.T
	m *HLSSessionManager
}

func newConvertRig(t *testing.T) convertRig {
	stubCaps(t)
	m := newTestManager(t)
	m.SetConvertLimits(480, 2)
	return convertRig{t, m}
}

func (r convertRig) start(owner, id, key string, cost int) (*HLSSession, error) {
	r.t.Helper()
	return r.m.GetOrStart(r.t.Context(), HLSStartOpts{
		Owner: owner, Playback: "p1-" + id, Key: key, KnownDurationSec: 600, ForceVOD: true, Source: &fakeSource{}, ConvertCost: cost,
	})
}

func (r convertRig) play(owner, id string, cost int) (*HLSSession, error) {
	r.t.Helper()
	if !r.m.RegisterPlayback(owner, "p1-"+id) {
		r.t.Fatal("not registered")
	}
	return r.start(owner, id, id, cost)
}

func (r convertRig) must(owner, id string, cost int) *HLSSession {
	r.t.Helper()
	s, err := r.play(owner, id, cost)
	if err != nil {
		r.t.Fatalf("%s: %v", id, err)
	}
	return s
}

func (r convertRig) used() (n int) {
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	for _, c := range r.m.converting {
		n += c
	}
	return n
}

func (r convertRig) status(owner, id, want string) {
	r.t.Helper()
	if got := r.m.PlaybackStatus(owner, "p1-"+id); got != want {
		r.t.Fatalf("%s is %q, want %q", id, got, want)
	}
}

func TestConversionSlotsAreSharedByCost(t *testing.T) {
	r := newConvertRig(t)
	r.must("u1", "a", 1)
	r.must("u2", "b", 1)
	if _, err := r.play("u3", "c", 1); !errors.Is(err, ErrTooManySessions) {
		t.Fatalf("a third conversion: %v", err)
	}
	r.status("u3", "c", "busy")
	r.status("u1", "a", "active")
	r.m.ReleasePlayback("u1", "p1-a")
	if _, err := r.play("u3", "heavy", 2); !errors.Is(err, ErrTooManySessions) {
		t.Fatalf("an expensive one beside another: %v", err)
	}
	r.m.ReleasePlayback("u2", "p1-b")
	r.must("u3", "again", 5) // more than there is: it runs alone, not never
	if r.used() != 2 {
		t.Fatalf("%d in use", r.used())
	}
	if _, err := r.play("u1", "d", 1); !errors.Is(err, ErrTooManySessions) {
		t.Fatalf("one beside an expensive one: %v", err)
	}
	r.m.ReleasePlayback("u3", "p1-again")
	if r.used() != 0 {
		t.Fatal("slots leaked")
	}
}

func TestOnlyConversionsWithACostAreLimited(t *testing.T) {
	r := newConvertRig(t)
	r.must("u1", "a", 2)
	s := r.must("u2", "torrent", 0)
	if s.spec.scaleHeight() != 1080 {
		t.Fatalf("a torrent was capped at %d", s.spec.scaleHeight())
	}
	r.m.RegisterPlayback("u3", "p1-music")
	if _, err := r.m.GetOrStart(t.Context(), HLSStartOpts{Owner: "u3", Playback: "p1-music", Key: "m", KnownDurationSec: 60,
		Source: &fakeSource{}, AudioOnly: true, ConvertCost: 2}); err != nil {
		t.Fatalf("audio only: %v", err)
	}
	free := newTestManager(t) // the primary sets no limits
	for _, id := range []string{"x", "y", "z"} {
		if got := (convertRig{t, free}).must("u1", id, 2).spec.scaleHeight(); got != 1080 {
			t.Fatalf("capped at %d without limits", got)
		}
	}
}

func TestConversionIsCappedAt480Lines(t *testing.T) {
	r := newConvertRig(t)
	if args := strings.Join(r.must("u1", "a", 1).spec.args(0), " "); !strings.Contains(args, "min(480,ih)") {
		t.Fatalf("args: %s", args)
	}
}

// The last explicit Play wins, among the same user's and only if that is enough.
func TestNewPlayEndsTheUsersOlderConversion(t *testing.T) {
	r := newConvertRig(t)
	r.must("u1", "old", 2)
	r.must("u1", "new", 2)
	r.status("u1", "old", "replaced")
	r.status("u1", "new", "active")

	r.m.ReleasePlayback("u1", "p1-new")
	r.must("u1", "mine", 1)
	r.must("u2", "other", 1)
	if _, err := r.play("u1", "big", 2); !errors.Is(err, ErrTooManySessions) {
		t.Fatalf("got %v", err)
	}
	r.status("u1", "mine", "active") // ending it would not have been enough
	r.status("u2", "other", "active")
	r.must("u1", "small", 1)
	r.status("u1", "mine", "replaced")
	r.status("u2", "other", "active")
}

func TestAutoplayAndOlderPlaysEndNobody(t *testing.T) {
	r := newConvertRig(t)
	r.m.RegisterPlayback("u1", "p1-early")
	r.must("u1", "a", 2)
	r.m.RegisterPassivePlayback("u1", "p1-auto")
	for _, id := range []string{"auto", "early"} {
		if _, err := r.start("u1", id, id, 2); !errors.Is(err, ErrTooManySessions) {
			t.Fatalf("%s: %v", id, err)
		}
	}
	r.status("u1", "a", "active")
}

// Another audio track is another session of the same playback.
func TestSwitchingTracksKeepsTheSlot(t *testing.T) {
	r := newConvertRig(t)
	first := r.must("u1", "a", 2)
	for _, key := range []string{"a-track2", "a"} {
		s, err := r.start("u1", "a", key, 2)
		if err != nil || s == first {
			t.Fatalf("%s: %v", key, err)
		}
	}
	first.mu.Lock()
	defer first.mu.Unlock()
	if !first.dead || r.used() != 2 {
		t.Fatalf("dead=%v, %d in use", first.dead, r.used())
	}
}

func TestFailedStartGivesTheSlotBack(t *testing.T) {
	r := newConvertRig(t)
	SetCachedForTesting(&Capabilities{FFmpegPath: "/nonexistent/ffmpeg", Preferred: "libx264"})
	if _, err := r.play("u1", "a", 2); err == nil || errors.Is(err, ErrTooManySessions) {
		t.Fatalf("got %v", err)
	}
	if r.used() != 0 {
		t.Fatal("slots leaked")
	}
}

// Many plays at once end with one conversion, nothing leaked and nothing stuck.
func TestConversionSlotsUnderContention(t *testing.T) {
	r := newConvertRig(t)
	var wg sync.WaitGroup
	for _, owner := range []string{"u1", "u2", "u3"} {
		for _, id := range []string{"a", "b", "c", "d"} {
			id = owner + id
			r.m.RegisterPlayback(owner, "p1-"+id)
			wg.Add(1)
			go func() {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				_, err := r.m.GetOrStart(ctx, HLSStartOpts{Owner: owner, Playback: "p1-" + id, Key: id, KnownDurationSec: 600, Source: &fakeSource{}, ConvertCost: 2})
				if err != nil && !errors.Is(err, ErrTooManySessions) && !errors.Is(err, ErrPlaybackReplaced) {
					t.Errorf("%s: %v", id, err)
				}
			}()
		}
	}
	wg.Wait()
	if n := r.used(); n != 2 {
		t.Fatalf("%d in use", n)
	}
	for _, owner := range []string{"u1", "u2", "u3"} {
		for _, id := range []string{"a", "b", "c", "d"} {
			r.m.ReleasePlayback(owner, "p1-"+owner+id)
		}
	}
	if n := r.used(); n != 0 {
		t.Fatalf("%d leaked", n)
	}
}

// Copying costs nothing; when the copy turns out impossible, converting does.
func TestCopyTakesASlotOnlyWhenItBecomesAConversion(t *testing.T) {
	installFastCapsForTest(t)
	good := makeClip(t, "a.mkv", 0, "b-adapt=0")
	m := newTestManager(t)
	m.SetConvertLimits(480, 2)
	r := convertRig{t, m}
	r.must("u2", "busy", 2)
	o := good.opts(t, m, "copy")
	o.ConvertCost = 1
	if s := startSession(t, m, o); !s.CopiesVideo() || r.used() != 2 {
		t.Fatalf("copies=%v, %d in use", s.CopiesVideo(), r.used())
	}
	open := makeClip(t, "open.mkv", 2, "b-adapt=0:open-gop=1").opts(t, m, "open")
	open.ConvertCost = 1
	if _, err := m.GetOrStart(t.Context(), open); !errors.Is(err, ErrTooManySessions) {
		t.Fatalf("got %v", err)
	}
	r.status("u1", "open", "busy")
}
