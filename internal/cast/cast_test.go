package cast

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/cast/casttest"
)

const testHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

var (
	ana  = &auth.Claims{UserID: 2, Username: "ana", Role: auth.RoleUser}
	bia  = &auth.Claims{UserID: 3, Username: "bia", Role: auth.RoleUser}
	root = &auth.Claims{UserID: 1, Username: "root", Role: auth.RoleAdmin}
)

type fakeContent struct {
	name     string
	data     []byte
	missing  bool
	open     func(ctx context.Context) (io.ReadSeekCloser, error)
	held     atomic.Int32
	released atomic.Int32
}

type nopCloser struct{ io.ReadSeeker }

func (nopCloser) Close() error { return nil }

func (f *fakeContent) Hold(int, string, string)    { f.held.Add(1) }
func (f *fakeContent) Release(int, string, string) { f.released.Add(1) }
func (f *fakeContent) Stat(context.Context, int, string, int) (File, error) {
	if f.missing {
		return File{}, errors.New("gone")
	}
	return File{Name: "Pasta/" + f.name, Size: int64(len(f.data))}, nil
}
func (f *fakeContent) Open(ctx context.Context, _ int, _ string, _ int, _ File) (io.ReadSeekCloser, error) {
	if f.open != nil {
		return f.open(ctx)
	}
	return nopCloser{bytes.NewReader(f.data)}, nil
}

type fixture struct {
	t       *testing.T
	m       *Manager
	tv      *casttest.TV
	content *fakeContent
	media   *httptest.Server
	allow   atomic.Value // func() (bool, error)
}

// quick is every limit scaled down; a test changes the one it is about.
var quick = Timing{
	Poll: 10 * time.Millisecond, Start: 1500 * time.Millisecond, Resend: 60 * time.Millisecond, Nudge: 60 * time.Millisecond,
	Quarantine: 100 * time.Millisecond, Free: 2 * time.Second, Lost: 150 * time.Millisecond,
	Stalled: time.Minute, Paused: time.Minute, Unread: 80 * time.Millisecond, Keep: time.Minute,
	Save: 50 * time.Millisecond,
}

func newFixture(t *testing.T, change ...func(*Timing)) *fixture {
	t.Helper()
	timing := quick
	for _, fn := range change {
		fn(&timing)
	}
	f := &fixture{t: t, tv: casttest.NewTV(t, "127.0.0.2"), content: &fakeContent{name: "Filme.mkv", data: []byte("0123456789")}}
	f.allow.Store(func() (bool, error) { return true, nil })
	var handler atomic.Value
	f.media = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.Load().(*Manager).ServeHTTP(w, r) }))
	t.Cleanup(f.media.Close)
	f.m = New(Config{
		Client:   NewClient(netip.MustParsePrefix("127.0.0.0/8"), netip.MustParseAddr("127.0.0.1")),
		MediaURL: f.media.URL + "/", Content: f.content, Timing: timing,
		Allowed: func(context.Context, *auth.Claims, int64, string, []int) (bool, error) {
			return f.allow.Load().(func() (bool, error))()
		},
	})
	handler.Store(f.m)
	t.Cleanup(f.m.Close)
	return f
}

func (f *fixture) device() Device {
	return Device{ID: 7, Name: "Sala", Location: f.tv.Location, Host: f.tv.Host, UDN: "uuid:tv"}
}

func (f *fixture) start(change ...func(*Request)) View {
	f.t.Helper()
	req := Request{Claims: ana, Device: f.device(), Hash: testHash, File: 1}
	for _, fn := range change {
		fn(&req)
	}
	v, err := f.m.Start(f.t.Context(), req)
	if err != nil {
		f.t.Fatal(err)
	}
	return v
}

func (f *fixture) view(id string) View {
	f.t.Helper()
	v, err := f.m.Get(id, root)
	if err != nil {
		f.t.Fatal(err)
	}
	return v
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(3 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting: %s", what)
}

func (f *fixture) playing() View {
	f.t.Helper()
	v := f.start()
	eventually(f.t, "playing", func() bool { return f.view(v.ID).State == StatePlaying })
	return v
}

func (f *fixture) ends(id, reason string) {
	f.t.Helper()
	eventually(f.t, "end", func() bool { return f.view(id).State == StateEnded })
	if got := f.view(id).Reason; got != reason {
		f.t.Fatalf("reason %q, want %q", got, reason)
	}
}

func (f *fixture) free() {
	f.t.Helper()
	eventually(f.t, "TV free", func() bool { busy, _, _ := f.m.Busy(f.tv.Host, ana); return !busy })
}

func TestPlaysPausesSeeksAndStops(t *testing.T) {
	f := newFixture(t)
	f.tv.Do(func(s *casttest.State) { s.Speed = 1; s.Position = 0 })
	v := f.start(func(r *Request) { r.Position = 1200 })
	if v.State != StateStarting || v.Title != "Filme" || v.Device != "Sala" || v.Position != 1200 {
		t.Fatalf("first view: %+v", v)
	}
	eventually(t, "at the position asked", func() bool { g := f.view(v.ID); return g.State == StatePlaying && g.Position >= 1200 })
	if g := f.view(v.ID); g.Duration != 6000 || g.Notice != "" {
		t.Fatalf("playing: %+v", g)
	}
	if err := f.m.Command(v.ID, ana, ActionPause, 0); err != nil {
		t.Fatal(err)
	}
	eventually(t, "paused", func() bool { return f.view(v.ID).State == StatePaused })
	if err := f.m.Command(v.ID, ana, ActionResume, 0); err != nil {
		t.Fatal(err)
	}
	eventually(t, "resumed", func() bool { return f.view(v.ID).State == StatePlaying })
	if err := f.m.Command(v.ID, ana, ActionSeek, 3000); err != nil {
		t.Fatal(err)
	}
	eventually(t, "sought", func() bool { return f.view(v.ID).Position >= 3000 })
	if err := f.m.Stop(v.ID, ana); err != nil {
		t.Fatal(err)
	}
	f.ends(v.ID, "stopped_here")
	if g := f.view(v.ID); g.Position < 3000 {
		t.Fatalf("the last position is kept: %+v", g)
	}
	f.free()
	if s := f.tv.Now(); s.Transport != "STOPPED" || s.Count("Stop") != 1 {
		t.Fatalf("TV left as %+v", s)
	}
	if f.content.held.Load() != 1 || f.content.released.Load() != 1 {
		t.Fatal("the torrent is held and released once")
	}
	if err := f.m.Command(v.ID, ana, ActionPause, 0); !errors.Is(err, ErrNoSession) {
		t.Fatalf("command after the end: %v", err)
	}
}

func TestMetadataNamesVideoAndSubtitle(t *testing.T) {
	f := newFixture(t)
	f.content.name = `A & "B" <c>.mp4`
	v := f.start(func(r *Request) { r.Subtitle = []byte("1\n00:00:01,000 --> 00:00:02,000\noi\n") })
	eventually(t, "playing", func() bool { return f.view(v.ID).State == StatePlaying })
	s := f.tv.Now()
	sub := strings.TrimSuffix(s.URI, "video.mp4") + "sub.srt"
	for _, want := range []string{"A &amp; &#34;B&#34; &lt;c&gt;", "http-get:*:video/mp4:", `size="10"`, ">" + s.URI + "<", `pv:subtitleFileUri="` + sub, "sec:CaptionInfoEx"} {
		if !strings.Contains(s.Metadata, want) {
			t.Errorf("metadata lacks %q: %s", want, s.Metadata)
		}
	}
	resp, err := f.tv.Fetch(t.Context(), "GET", sub, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(body), "oi") || resp.Header.Get("Content-Type") != "text/srt; charset=utf-8" {
		t.Fatalf("subtitle: %d %q %v", resp.StatusCode, body, resp.Header)
	}
}

// What a real TV did: an error answer to a Play it then obeyed.
func TestErrorAnswerThatPlayed(t *testing.T) {
	f := newFixture(t)
	f.tv.Do(func(s *casttest.State) { s.Fault = map[string]int{"Play": 501, "SetAVTransportURI": 500} })
	f.playing()
}

func TestPlayIsSentOnceMore(t *testing.T) {
	f := newFixture(t)
	f.tv.Do(func(s *casttest.State) { s.Refuse = map[string]bool{"Play": true} })
	v := f.start()
	eventually(t, "first Play", func() bool { return f.tv.Now().Count("Play") == 1 })
	f.tv.Do(func(s *casttest.State) { s.Refuse = nil })
	eventually(t, "playing", func() bool { return f.view(v.ID).State == StatePlaying })
	if n := f.tv.Now().Count("Play"); n != 2 {
		t.Fatalf("Play sent %d times", n)
	}
}

// Seen on an LG webOS 3.5: every video after the first says PLAYING and stays on
// the first frame until it is paused and played.
func TestTVHangingOnTheFirstFrameIsNudged(t *testing.T) {
	f := newFixture(t)
	f.tv.Do(func(s *casttest.State) { s.Hangs = true })
	f.playing()
	if s := f.tv.Now(); s.Count("Pause") != 1 || s.Count("Play") != 2 {
		t.Fatalf("sent %v", s.Actions)
	}
}

func TestTVLeftPausedAtZeroIsPlayed(t *testing.T) {
	f := newFixture(t)
	f.tv.Do(func(s *casttest.State) { s.Hangs = true })
	v := f.start()
	eventually(t, "first Play", func() bool { return f.tv.Now().Count("Play") == 1 })
	f.tv.Do(func(s *casttest.State) { s.Transport = "PAUSED_PLAYBACK" })
	eventually(t, "playing", func() bool { return f.view(v.ID).State == StatePlaying })
}

// Another video opened between the pause and the play is left alone.
func TestNudgeStopsWhenTheTVIsTaken(t *testing.T) {
	f := newFixture(t, func(tm *Timing) { tm.Poll = 200 * time.Millisecond; tm.Start = 800 * time.Millisecond })
	f.tv.Do(func(s *casttest.State) { s.Hangs = true })
	v := f.start()
	eventually(t, "nudge", func() bool { return f.tv.Now().Count("Pause") == 1 })
	f.tv.Do(func(s *casttest.State) { s.URI, s.Hangs = "http://127.0.0.1/other", false })
	f.ends(v.ID, "tv_did_not_play")
	if n := f.tv.Now().Count("Play"); n != 1 {
		t.Fatalf("Play sent %d times", n)
	}
}

func TestNudgesAreFew(t *testing.T) {
	f := newFixture(t, func(tm *Timing) { tm.Start = 600 * time.Millisecond })
	f.tv.Do(func(s *casttest.State) { s.Frozen = true })
	f.ends(f.start().ID, "tv_did_not_play")
	if n := f.tv.Now().Count("Pause"); n != maxNudges {
		t.Fatalf("nudged %d times", n)
	}
}

func TestStartFailures(t *testing.T) {
	short := func(tm *Timing) { tm.Start = 200 * time.Millisecond }
	for name, c := range map[string]struct {
		change func(*casttest.State)
		reason string
	}{
		"frozen at zero":  {func(s *casttest.State) { s.Frozen = true }, "tv_did_not_play"},
		"refuses to play": {func(s *casttest.State) { s.Refuse = map[string]bool{"Play": true} }, "tv_did_not_play"},
		"ignores the URL": {func(s *casttest.State) { s.Refuse = map[string]bool{"SetAVTransportURI": true} }, "tv_did_not_play"},
		"another TV":      {func(s *casttest.State) { s.UDN = "uuid:other" }, "tv_changed"},
		"off":             {func(s *casttest.State) { s.Off = true }, "tv_unreachable"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, short)
			f.tv.Do(c.change)
			v := f.start()
			f.ends(v.ID, c.reason)
			f.free()
			if f.content.released.Load() != 1 {
				t.Fatal("torrent not released")
			}
			if s := f.tv.Now(); c.reason == "tv_changed" && len(s.Actions) != 0 {
				t.Fatalf("a TV with another identity was commanded: %v", s.Actions)
			}
		})
	}
}

func TestSeekThatNeverHappensKeepsPlaying(t *testing.T) {
	f := newFixture(t, func(tm *Timing) { tm.Start = 300 * time.Millisecond })
	f.tv.Do(func(s *casttest.State) { s.Refuse = map[string]bool{"Seek": true}; s.Speed = 1 })
	v := f.start(func(r *Request) { r.Position = 3000 })
	eventually(t, "notice", func() bool { return f.view(v.ID).Notice == NoticeSeek })
	eventually(t, "real position", func() bool { g := f.view(v.ID); return g.State == StatePlaying && g.Position < 100 })
}

// Until the TV is where the viewer asked, zero is not a position to report:
// clients save what they read.
func TestStartingKeepsThePositionAsked(t *testing.T) {
	f := newFixture(t)
	f.tv.Do(func(s *casttest.State) { s.Refuse = map[string]bool{"Seek": true}; s.Speed = 1 })
	v := f.start(func(r *Request) { r.Position = 3000 })
	eventually(t, "seek sent", func() bool { return f.tv.Now().Count("Seek") > 0 })
	if g := f.view(v.ID); g.State != StateStarting || g.Position != 3000 {
		t.Fatalf("during the seek: %+v", g)
	}
	_ = f.m.Stop(v.ID, ana)
	f.ends(v.ID, "stopped_here")
	if g := f.view(v.ID); g.Position != 3000 {
		t.Fatalf("after giving up: %+v", g)
	}
}

// Not knowing what the TV plays is silence, not somebody else's video.
func TestUnreadableURLIsNotOtherMedia(t *testing.T) {
	for name, change := range map[string]func(*casttest.State){
		"GetMediaInfo fails": func(s *casttest.State) { s.HideURI = true; s.Fault = map[string]int{"GetMediaInfo": 500} },
		"no URL at all":      func(s *casttest.State) { s.HideURI, s.URI = true, "" },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, func(tm *Timing) { tm.Free = 500 * time.Millisecond })
			v := f.playing()
			f.tv.Do(change)
			f.ends(v.ID, "tv_lost")
			f.free()
			if s := f.tv.Now(); s.Count("Stop") == 0 || s.Transport != "STOPPED" {
				t.Fatalf("left playing: %+v", s)
			}
		})
	}
}

func TestEndings(t *testing.T) {
	for name, c := range map[string]struct {
		timing func(*Timing)
		change func(*casttest.State)
		reason string
	}{
		"end of the film":    {nil, func(s *casttest.State) { s.Position = s.Duration - 1; s.Speed = 10 }, "finished"},
		"stopped on the TV":  {nil, func(s *casttest.State) { s.Transport, s.Position, s.URI = "STOPPED", 0, "" }, "stopped_on_tv"},
		"another video":      {nil, func(s *casttest.State) { s.URI = "http://127.0.0.9/x" }, "other_media"},
		"TV switched off":    {nil, func(s *casttest.State) { s.Off = true }, "tv_lost"},
		"frozen in the film": {func(tm *Timing) { tm.Stalled = 80 * time.Millisecond }, func(s *casttest.State) { s.Frozen = true }, "stalled"},
		"paused for too long": {func(tm *Timing) { tm.Paused = 80 * time.Millisecond },
			func(s *casttest.State) { s.Transport = "PAUSED_PLAYBACK" }, "paused_too_long"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, func(tm *Timing) {
				tm.Free = 500 * time.Millisecond
				if c.timing != nil {
					c.timing(tm)
				}
			})
			v := f.playing()
			f.tv.Do(c.change)
			f.ends(v.ID, c.reason)
			if f.view(v.ID).Position == 0 {
				t.Fatal("the zero a stopped TV reports is not a position")
			}
			f.free()
			if s := f.tv.Now(); c.reason == "other_media" && (s.Count("Stop") != 0 || s.Transport != "PLAYING") {
				t.Fatal("somebody else's video was stopped")
			}
		})
	}
}

func TestToleratedStall(t *testing.T) {
	f := newFixture(t, func(tm *Timing) { tm.Stalled = 2 * time.Second })
	v := f.playing()
	f.tv.Do(func(s *casttest.State) { s.Frozen = true })
	time.Sleep(150 * time.Millisecond)
	f.tv.Do(func(s *casttest.State) { s.Frozen = false })
	time.Sleep(50 * time.Millisecond)
	if g := f.view(v.ID); g.State != StatePlaying {
		t.Fatalf("a stall ended the session: %+v", g)
	}
}

func TestPermission(t *testing.T) {
	t.Run("taken away, with the TV hanging on a command", func(t *testing.T) {
		f := newFixture(t)
		v := f.playing()
		f.tv.Do(func(s *casttest.State) { s.Hang = map[string]bool{"Seek": true} })
		if err := f.m.Command(v.ID, ana, ActionSeek, 50); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Millisecond)
		began := time.Now()
		f.allow.Store(func() (bool, error) { return false, nil })
		f.ends(v.ID, "not_allowed")
		if took := time.Since(began); took > time.Second {
			t.Fatalf("revocation waited %s for the TV", took)
		}
		f.free()
		if f.tv.Now().Transport == "PLAYING" {
			t.Fatal("still playing")
		}
	})
	t.Run("unreadable for a moment is not a refusal", func(t *testing.T) {
		f := newFixture(t, func(tm *Timing) { tm.Unread = 3 * time.Second })
		v := f.playing()
		f.allow.Store(func() (bool, error) { return false, errors.New("db") })
		time.Sleep(60 * time.Millisecond)
		if f.view(v.ID).State != StatePlaying {
			t.Fatal("ended on a passing failure")
		}
	})
	t.Run("unreadable for long is", func(t *testing.T) {
		f := newFixture(t)
		v := f.playing()
		f.allow.Store(func() (bool, error) { return false, errors.New("db") })
		f.ends(v.ID, "not_allowed")
	})
}

func TestOneSessionPerTV(t *testing.T) {
	f := newFixture(t)
	other := casttest.NewTV(t, "127.0.0.3") // the same UDN, another box
	v := f.playing()
	if _, err := f.m.Start(t.Context(), Request{Claims: bia, Device: f.device(), Hash: testHash}); !errors.Is(err, ErrBusy) {
		t.Fatalf("second session: %v", err)
	}
	second := f.start(func(r *Request) {
		r.Claims = bia
		r.Device = Device{ID: 8, Name: "Quarto", Location: other.Location, Host: other.Host, UDN: "uuid:tv"}
	})
	eventually(t, "both playing", func() bool { return f.view(second.ID).State == StatePlaying && f.view(v.ID).State == StatePlaying })

	for name, c := range map[string]struct {
		claims *auth.Claims
		sees   bool
		mine   bool
	}{"owner": {ana, true, true}, "admin": {root, true, false}, "other": {bia, false, false}} {
		if busy, v, mine := f.m.Busy(f.tv.Host, c.claims); !busy || (v != nil) != c.sees || mine != c.mine {
			t.Errorf("%s sees busy=%v session=%v mine=%v", name, busy, v, mine)
		}
	}
	if _, err := f.m.Get(v.ID, bia); !errors.Is(err, ErrNoSession) {
		t.Error("another user reads the session")
	}
	if err := f.m.Stop(v.ID, bia); !errors.Is(err, ErrNoSession) {
		t.Error("another user stops the session")
	}
	if err := f.m.Command(v.ID, bia, ActionPause, 0); !errors.Is(err, ErrNoSession) {
		t.Error("another user commands the session")
	}
	if err := f.m.Command(v.ID, ana, "explode", 0); !errors.Is(err, ErrBadCommand) {
		t.Error("unknown command accepted")
	}
	f.m.EndDevice(8)
	f.ends(second.ID, "not_allowed")
	if f.view(v.ID).State != StatePlaying {
		t.Error("ending one TV touched the other")
	}
	if err := f.m.Stop(v.ID, root); err != nil {
		t.Fatal(err)
	}
	f.ends(v.ID, "stopped_here")
}

func TestCommandsDoNotPileUp(t *testing.T) {
	f := newFixture(t)
	v := f.playing()
	f.tv.Do(func(s *casttest.State) { s.Hang = map[string]bool{"Pause": true} })
	_ = f.m.Command(v.ID, ana, ActionPause, 0)
	time.Sleep(30 * time.Millisecond)
	_ = f.m.Command(v.ID, ana, ActionPause, 0)
	if err := f.m.Command(v.ID, ana, ActionPause, 0); !errors.Is(err, ErrPendingOrder) {
		t.Fatalf("third command: %v", err)
	}
}

// A command without an answer may still arrive: the TV stays reserved until
// that can no longer hit the next session.
func TestQuarantineAfterUnansweredCommand(t *testing.T) {
	f := newFixture(t, func(tm *Timing) { tm.Quarantine = 400 * time.Millisecond })
	v := f.playing()
	f.tv.Do(func(s *casttest.State) { s.Hang = map[string]bool{"Seek": true} })
	_ = f.m.Command(v.ID, ana, ActionSeek, 100)
	time.Sleep(30 * time.Millisecond)
	_ = f.m.Stop(v.ID, ana)
	f.ends(v.ID, "stopped_here")
	eventually(t, "TV stopped", func() bool { return f.tv.Now().Transport == "STOPPED" })
	time.Sleep(100 * time.Millisecond)
	if _, err := f.m.Start(t.Context(), Request{Claims: ana, Device: f.device(), Hash: testHash}); !errors.Is(err, ErrBusy) {
		t.Fatalf("reused during the quarantine: %v", err)
	}
	f.free()
	f.tv.Do(func(s *casttest.State) { s.Hang = nil })
	next := f.playing()
	// The residual risk: an old command lands on the new session. It can only
	// interrupt it; the old URL no longer serves anything.
	f.tv.Do(func(s *casttest.State) { s.Transport, s.Position = "STOPPED", 0 })
	f.ends(next.ID, "stopped_on_tv")
}

func TestNeverQuietTVIsFreedEventually(t *testing.T) {
	f := newFixture(t, func(tm *Timing) { tm.Free = 200 * time.Millisecond })
	v := f.playing()
	f.tv.Do(func(s *casttest.State) { s.Refuse = map[string]bool{"Stop": true} })
	_ = f.m.Stop(v.ID, ana)
	f.ends(v.ID, "stopped_here")
	f.free()
	if f.tv.Now().Count("Stop") < 2 {
		t.Fatal("Stop is repeated while the TV holds our URL")
	}
}

func TestStartRefusals(t *testing.T) {
	f := newFixture(t)
	f.content.missing = true
	if _, err := f.m.Start(t.Context(), Request{Claims: ana, Device: f.device(), Hash: testHash}); !errors.Is(err, ErrContent) {
		t.Fatalf("missing: %v", err)
	}
	f.content.missing, f.content.name = false, "a.avi"
	if _, err := f.m.Start(t.Context(), Request{Claims: ana, Device: f.device(), Hash: testHash}); !errors.Is(err, ErrFormat) {
		t.Fatalf("avi: %v", err)
	}
	if f.content.held.Load() != 2 || f.content.released.Load() != 2 {
		t.Fatal("a refused start must give the torrent back")
	}
	if busy, _, _ := f.m.Busy(f.tv.Host, ana); busy || len(f.tv.Now().Actions) != 0 {
		t.Fatal("a refused start must not touch the TV")
	}
	f.m.Close()
	f.content.name = "a.mkv"
	if _, err := f.m.Start(t.Context(), Request{Claims: ana, Device: f.device(), Hash: testHash}); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed: %v", err)
	}
}

func TestEndedSessionsAreForgotten(t *testing.T) {
	f := newFixture(t, func(tm *Timing) { tm.Keep = 20 * time.Millisecond })
	v := f.playing()
	_ = f.m.Stop(v.ID, ana)
	f.ends(v.ID, "stopped_here")
	f.free()
	time.Sleep(30 * time.Millisecond)
	f.playing()
	if _, err := f.m.Get(v.ID, ana); !errors.Is(err, ErrNoSession) {
		t.Fatalf("old session: %v", err)
	}
}

func TestCloseStopsTheTV(t *testing.T) {
	f := newFixture(t)
	v := f.playing()
	f.m.Close()
	if f.tv.Now().Transport != "STOPPED" {
		t.Fatal("the TV keeps a URL that no longer exists")
	}
	f.ends(v.ID, "server_shutdown")
}

func TestCloseDoesNotWaitForAHungTV(t *testing.T) {
	f := newFixture(t)
	f.playing()
	f.tv.Do(func(s *casttest.State) { s.Hang = map[string]bool{"GetTransportInfo": true, "Stop": true} })
	began := time.Now()
	f.m.Close()
	if took := time.Since(began); took > closeWait+2*time.Second {
		t.Fatalf("Close took %s", took)
	}
}

func TestMediaPort(t *testing.T) {
	f := newFixture(t)
	v := f.playing()
	video := f.tv.Now().URI
	get := func(method, url, rng string) (int, string, http.Header) {
		t.Helper()
		resp, err := f.tv.Fetch(t.Context(), method, url, rng)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body), resp.Header
	}
	code, body, h := get("GET", video, "bytes=2-4")
	if code != 206 || body != "234" || h.Get("Content-Type") != "video/x-matroska" || h.Get("Contentfeatures.dlna.org") == "" {
		t.Fatalf("range: %d %q %v", code, body, h)
	}
	if code, body, h = get("HEAD", video, ""); code != 200 || body != "" || h.Get("Content-Length") != "10" {
		t.Fatalf("head: %d %v", code, h)
	}
	dir := video[:strings.LastIndex(video, "/")]
	for _, url := range []string{dir + "/video.mp4", dir + "/sub.srt", dir + "/../x", dir, f.media.URL + "/m/nope/video.mkv", f.media.URL + "/api/status", f.media.URL + "/"} {
		if code, _, _ := get("GET", url, ""); code != 404 {
			t.Errorf("%s: %d", url, code)
		}
	}
	if code, _, _ := get("POST", video, ""); code != 404 {
		t.Errorf("POST: %d", code)
	}
	intruder := casttest.NewTV(t, "127.0.0.4")
	resp, err := intruder.Fetch(t.Context(), "GET", video, "")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("another address reads the video: %d", resp.StatusCode)
	}
	f.content.open = func(context.Context) (io.ReadSeekCloser, error) { return nil, errors.New("gone") }
	if code, _, _ := get("GET", video, ""); code != 404 {
		t.Errorf("unopenable: %d", code)
	}
	_ = f.m.Stop(v.ID, ana)
	f.ends(v.ID, "stopped_here")
	if code, _, _ := get("GET", video, ""); code != 404 {
		t.Fatalf("the URL outlives its session: %d", code)
	}
}

// endless never runs out of bytes; stuck waits like a dead swarm.
type endless struct{ size int64 }

func (endless) Read(p []byte) (int, error) { return len(p), nil }
func (e endless) Seek(off int64, whence int) (int64, error) {
	if whence == io.SeekEnd {
		return e.size, nil
	}
	return off, nil
}
func (endless) Close() error { return nil }

type stuck struct {
	endless
	ctx context.Context
}

func (s stuck) Read([]byte) (int, error) { <-s.ctx.Done(); return 0, s.ctx.Err() }

func TestEndingCutsAnswersInProgress(t *testing.T) {
	for name, open := range map[string]func(ctx context.Context) (io.ReadSeekCloser, error){
		"TV not reading": func(context.Context) (io.ReadSeekCloser, error) { return endless{1 << 40}, nil },
		"dead swarm":     func(ctx context.Context) (io.ReadSeekCloser, error) { return stuck{endless{1 << 40}, ctx}, nil },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.content.open = open
			v := f.playing()
			url := f.tv.Now().URI
			got := make(chan error, 1)
			go func() {
				resp, err := f.tv.Fetch(context.Background(), "GET", url, "")
				if err == nil {
					defer func() { _ = resp.Body.Close() }()
					time.Sleep(100 * time.Millisecond) // let the socket fill up
					_, err = io.Copy(io.Discard, resp.Body)
				}
				got <- err
			}()
			time.Sleep(50 * time.Millisecond)
			_ = f.m.Stop(v.ID, ana)
			select {
			case err := <-got:
				if err == nil {
					t.Fatal("the answer completed")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("the answer goes on after the session ended")
			}
		})
	}
}

func TestMediaRequestsAreBounded(t *testing.T) {
	f := newFixture(t)
	f.content.open = func(ctx context.Context) (io.ReadSeekCloser, error) { return stuck{endless{1 << 40}, ctx}, nil }
	f.playing()
	url := f.tv.Now().URI
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var wg sync.WaitGroup
	for range maxRequests {
		wg.Go(func() {
			if resp, err := f.tv.Fetch(ctx, "GET", url, ""); err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
		})
	}
	eventually(t, "503", func() bool {
		resp, err := f.tv.Fetch(t.Context(), "HEAD", url, "")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusServiceUnavailable
	})
	cancel()
	wg.Wait()
}
