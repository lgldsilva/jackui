package transcode

import (
	"context"
	"errors"
	"io"
	"os"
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
		n += c.cost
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
	s := r.must("u2", "uncounted", 0)
	if s.spec.scaleHeight() != 1080 {
		t.Fatalf("a session without a cost was capped at %d", s.spec.scaleHeight())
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

// slowClose makes stop() take as long as the test wants, as a Drive read does.
type slowClose struct {
	fakeSource
	closing, gate chan struct{}
}

func (s *slowClose) Close() error { close(s.closing); <-s.gate; return nil }

func (r convertRig) slow(owner, id string, cost int) (*HLSSession, *slowClose) {
	r.t.Helper()
	src := &slowClose{closing: make(chan struct{}), gate: make(chan struct{})}
	time.AfterFunc(30*time.Second, func() { // a failed test must still end
		defer func() { _ = recover() }()
		close(src.gate)
	})
	r.m.RegisterPlayback(owner, "p1-"+id)
	s, err := r.m.GetOrStart(r.t.Context(), HLSStartOpts{Owner: owner, Playback: "p1-" + id, Key: id, KnownDurationSec: 600, ForceVOD: true, Source: src, ConvertCost: cost})
	if err != nil {
		r.t.Fatal(err)
	}
	return s, src
}

// inBackground runs a start that has to wait for a session still stopping.
func (r convertRig) inBackground(owner, id, key string, cost int) <-chan error {
	out := make(chan error, 1)
	go func() {
		_, err := r.start(owner, id, key, cost)
		out <- err
	}()
	return out
}

func (r convertRig) settles(what string, ch <-chan error) {
	r.t.Helper()
	select {
	case err := <-ch:
		if err != nil {
			r.t.Fatalf("%s: %v", what, err)
		}
	case <-time.After(10 * time.Second):
		r.t.Fatalf("%s is stuck", what)
	}
}

func (r convertRig) waits(what string, ch <-chan error) {
	r.t.Helper()
	select {
	case err := <-ch:
		r.t.Fatalf("%s did not wait: %v", what, err)
	case <-time.After(300 * time.Millisecond):
	}
}

// The same content may be asked for again while its old session, already out of
// the map, is still stopping. The new build must not wait for itself.
func TestReopeningAConversionThatIsStopping(t *testing.T) {
	for name, stop := range map[string]func(convertRig, *HLSSession){
		"idle session reaped": func(r convertRig, s *HLSSession) { r.m.Close(s.Key) },
		"audio track and back": func(r convertRig, _ *HLSSession) {
			_, _ = r.start("u1", "a", "a-track2", 2)
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newConvertRig(t)
			first, src := r.slow("u1", "a", 2)
			go stop(r, first)
			<-src.closing
			again := r.inBackground("u1", "a", "a", 2)
			r.waits("the new session", again)
			close(src.gate)
			r.settles("the new session", again)
			if name == "idle session reaped" { // the other case may end on either track
				if _, err := os.Stat(first.Dir); err != nil {
					t.Fatalf("the old session removed the new one's directory: %v", err)
				}
			}
			released := make(chan error, 1)
			go func() { r.m.ReleasePlayback("u1", "p1-a"); released <- nil }()
			r.settles("release", released)
			r.settles("another user", func() <-chan error {
				r.m.RegisterPlayback("u2", "p1-b")
				return r.inBackground("u2", "b", "b", 0)
			}())
		})
	}
}

// Giving up on a wait must not leave anything behind.
func TestCancelledWaitForASlot(t *testing.T) {
	r := newConvertRig(t)
	first, src := r.slow("u1", "a", 2)
	go r.m.Close(first.Key)
	<-src.closing
	r.m.RegisterPlayback("u2", "p1-b")
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	_, err := r.m.GetOrStart(ctx, HLSStartOpts{Owner: "u2", Playback: "p1-b", Key: "b", KnownDurationSec: 600, Source: &fakeSource{}, ConvertCost: 2})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
	close(src.gate)
}

// A session on its way out is about to free its slot: wait, do not refuse.
func TestSlotOfAStoppingSessionIsWaitedFor(t *testing.T) {
	r := newConvertRig(t)
	first, src := r.slow("u1", "a", 2)
	go r.m.Close(first.Key)
	<-src.closing
	r.m.RegisterPlayback("u2", "p1-b")
	next := r.inBackground("u2", "b", "b", 2)
	r.waits("the next viewer", next)
	close(src.gate)
	r.settles("the next viewer", next)
}

// One viewer changing tracks of a cheap video must not hold both slots.
func TestSwitchingTracksOfACheapVideoFreesTheOldSlot(t *testing.T) {
	r := newConvertRig(t)
	r.must("u1", "a", 1)
	if _, err := r.start("u1", "a", "a-track2", 1); err != nil {
		t.Fatal(err)
	}
	r.must("u2", "b", 1)
	if r.used() != 2 {
		t.Fatalf("%d in use", r.used())
	}
}

// Whoever changes track, or starts another video, already has the slot: a
// viewer who asks while the old session is stopping must not get it instead.
func TestTheSlotPassesOnWithoutBeingFree(t *testing.T) {
	for name, next := range map[string][2]string{"another track": {"a", "a-track2"}, "another video": {"new", "new"}} {
		t.Run(name, func(t *testing.T) {
			r := newConvertRig(t)
			first, src := r.slow("u1", "a", 2)
			r.m.RegisterPlayback("u1", "p1-new")
			mine := r.inBackground("u1", next[0], next[1], 2)
			<-src.closing
			r.m.RegisterPlayback("u2", "p1-b")
			other := r.inBackground("u2", "b", "b", 1)
			r.waits("the next session", mine)
			r.m.mu.Lock()
			held := 0
			for s, c := range r.m.converting {
				if s != first {
					held += c.cost
				}
			}
			r.m.mu.Unlock()
			if held != 2 {
				t.Errorf("the next session holds %d slots while it waits", held)
			}
			close(src.gate)
			r.settles("the next session", mine)
			select {
			case err := <-other:
				if !errors.Is(err, ErrTooManySessions) {
					t.Fatalf("the other viewer: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the other viewer is stuck")
			}
			if r.used() != 2 {
				t.Fatalf("%d in use", r.used())
			}
		})
	}
}

// A track that cannot fit must not cost the viewer what is playing.
func TestRefusedTrackLeavesTheOldSessionAlone(t *testing.T) {
	r := newConvertRig(t)
	first := r.must("u1", "a", 1)
	r.must("u2", "b", 1)
	if _, err := r.start("u1", "a", "a-track2", 2); !errors.Is(err, ErrTooManySessions) {
		t.Fatalf("got %v", err)
	}
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	if r.m.sess[first.Key] != first {
		t.Fatal("ended for nothing")
	}
}

// Several older videos of the user may have to go at once.
func TestNewPlayEndsSeveralOlderConversions(t *testing.T) {
	r := newConvertRig(t)
	r.must("u1", "a", 1)
	r.must("u1", "b", 1)
	r.must("u1", "c", 2)
	r.status("u1", "a", "replaced")
	r.status("u1", "b", "replaced")
	if r.used() != 2 {
		t.Fatalf("%d in use", r.used())
	}
}

// Clients without a managed playback reuse the key, and so the directory.
func TestLegacyClientReopensWhileStopping(t *testing.T) {
	r := newConvertRig(t)
	src := &slowClose{closing: make(chan struct{}), gate: make(chan struct{})}
	open := func(src io.ReadSeeker) (*HLSSession, error) {
		return r.m.GetOrStart(t.Context(), HLSStartOpts{Owner: "u1", Key: "a", KnownDurationSec: 600, Source: src, ConvertCost: 1})
	}
	first, err := open(src)
	if err != nil {
		t.Fatal(err)
	}
	go r.m.Close(first.Key)
	<-src.closing
	again := make(chan error, 1)
	go func() { _, err := open(&fakeSource{}); again <- err }()
	r.waits("the new session", again)
	close(src.gate)
	r.settles("the new session", again)
	if _, err := os.Stat(first.Dir); err != nil {
		t.Fatal(err)
	}
}

// The directory must be there also when it was a copy that waited.
func TestFailedCopyThatWaitedHasItsDirectory(t *testing.T) {
	installFastCapsForTest(t)
	m := newTestManager(t)
	m.SetConvertLimits(480, 2)
	r := convertRig{t, m}
	open := makeClip(t, "open.mkv", 2, "b-adapt=0:open-gop=1").opts(t, m, "a")
	open.ConvertCost = 2
	first, src := r.slow("u1", "a", 2)
	go m.Close(first.Key)
	<-src.closing
	again := make(chan error, 1)
	go func() {
		s, err := m.GetOrStart(t.Context(), open)
		if err == nil {
			err = s.WaitForMaster(t.Context(), 20*time.Second)
		}
		again <- err
	}()
	time.Sleep(2 * time.Second) // the copy fails and the conversion waits
	close(src.gate)
	select {
	case err := <-again:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(40 * time.Second):
		t.Fatal("stuck")
	}
}

func TestConvertHeightCapsARequestedQuality(t *testing.T) {
	r := newConvertRig(t)
	if !r.m.SingleRendition() || newTestManager(t).SingleRendition() || (*HLSSessionManager)(nil).SingleRendition() {
		t.Fatal("only a node with conversion slots is limited to one rendition")
	}
	for _, c := range []struct{ asked, cost, want int }{
		{0, 1, 480}, {1080, 1, 480}, {480, 1, 480}, {360, 1, 360}, {1080, 0, 1080}, {0, 0, 0},
	} {
		if got := r.m.convertHeight(HLSStartOpts{ConvertCost: c.cost, Variant: Variant{Height: c.asked}}); got != c.want {
			t.Errorf("asked %d, cost %d: %d, want %d", c.asked, c.cost, got, c.want)
		}
	}
	if got := newTestManager(t).convertHeight(HLSStartOpts{ConvertCost: 2, Variant: Variant{Height: 720}}); got != 720 {
		t.Errorf("a node without limits: %d", got)
	}
}
