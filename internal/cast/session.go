package cast

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"path"
	"strings"
	"sync"
	"time"
)

// Session states.
const (
	StateStarting = "starting"
	StatePlaying  = "playing"
	StatePaused   = "paused"
	StateEnded    = "ended"
)

// Commands of a session.
const (
	ActionPause  = "pause"
	ActionResume = "resume"
	ActionSeek   = "seek"
)

// Why a session ended: the error text is the reason clients translate.
var (
	errByUser     = errors.New("stopped_here")
	errFinished   = errors.New("finished")
	errTVStopped  = errors.New("stopped_on_tv")
	errOtherMedia = errors.New("other_media")
	errLost       = errors.New("tv_lost")
	errStalled    = errors.New("stalled")
	errPausedLong = errors.New("paused_too_long")
	errRevoked    = errors.New("not_allowed")
	errShutdown   = errors.New("server_shutdown")
	errNoAnswer   = errors.New("tv_unreachable")
	errIdentity   = errors.New("tv_changed")
	errNotPlaying = errors.New("tv_did_not_play")
)

// NoticeSeek: the TV plays, but not from the position asked.
const NoticeSeek = "seek_failed"

// NoticeSubtitleOffset: the sync offset removed every cue, so the TV plays
// without the subtitle.
const NoticeSubtitleOffset = "subtitle_offset_empty"

const (
	finishedShare = 0.9 // the library's own "watched" threshold
	seekSlack     = 30.0
	minSeek       = 5.0
	strikes       = 2 // readings in a row before believing the TV let go
)

// View is a session as clients see it.
type View struct {
	ID        string  `json:"id"`
	DeviceID  int64   `json:"deviceId"`
	Device    string  `json:"device"`
	InfoHash  string  `json:"infoHash"`
	FileIndex int     `json:"fileIndex"`
	Title     string  `json:"title"`
	State     string  `json:"state"`
	Position  float64 `json:"position"`
	Duration  float64 `json:"duration"`
	Notice    string  `json:"notice,omitempty"`
	Reason    string  `json:"reason,omitempty"`
}

type command struct {
	action   string
	position float64
}

// session is one playback. Its run goroutine alone commands the TV; ctx ends
// it from anywhere, and with it the media URL and the call in flight.
type session struct {
	m        *Manager
	id       string
	token    string
	req      Request
	file     File
	ext      string
	ctx      context.Context // NOSONAR: go:S8242 — the playback's lifetime, not a request's
	cancel   context.CancelCauseFunc
	commands chan command
	requests chan struct{}

	// unsure is when a command last got no conclusive answer.
	unsure time.Time

	mu      sync.Mutex
	view    View
	endedAt time.Time
	control string // where the TV takes commands; empty until it gets one
}

func (s *session) controlURL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.control
}

func (s *session) setControl(url string) {
	s.mu.Lock()
	s.control = url
	s.mu.Unlock()
}

// redirect follows the TV to another port. One not commanded yet finds its own
// way.
func (s *session) redirect(url string) {
	s.mu.Lock()
	if s.control != "" {
		s.control = url
	}
	s.mu.Unlock()
}

func (s *session) snapshot() View {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.view
}

func (s *session) update(fn func(v *View)) {
	s.mu.Lock()
	fn(&s.view)
	s.mu.Unlock()
}

func (s *session) endedBefore(t time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.endedAt.IsZero() && s.endedAt.Before(t)
}

func (s *session) finish(reason error) {
	s.mu.Lock()
	s.view.State, s.view.Reason, s.endedAt = StateEnded, reason.Error(), time.Now()
	s.mu.Unlock()
}

// load proves the file can be served before the TV hears about it.
func (s *session) load(ctx context.Context) error {
	r := s.req
	file, err := s.m.cfg.Content.Stat(ctx, r.Claims.UserID, r.Hash, r.File)
	if err != nil {
		return errors.Join(ErrContent, err)
	}
	s.file, s.ext = file, strings.ToLower(path.Ext(file.Name))
	if mimeByExt[s.ext] == "" {
		return ErrFormat
	}
	s.update(func(v *View) { v.Title = strings.TrimSuffix(path.Base(file.Name), path.Ext(file.Name)) })
	return nil
}

func (s *session) mediaURL(name string) string {
	return s.m.cfg.MediaURL + mediaPrefix + s.token + "/" + name
}

func (s *session) videoURL() string { return s.mediaURL("video" + s.ext) }

// watchPermission has its own clock: a TV that hangs on a command must not
// delay a revocation.
func (s *session) watchPermission() {
	t := s.m.cfg.Timing
	last := time.Now()
	for s.sleep(t.Poll) {
		ctx, cancel := context.WithTimeout(s.ctx, t.Poll)
		ok, err := s.m.cfg.Allowed(ctx, s.req.Claims, s.req.Device.ID, s.req.Hash, s.req.files())
		cancel()
		switch {
		case s.ctx.Err() != nil:
			return
		case err == nil && ok:
			last = time.Now()
		case err == nil || time.Since(last) > t.Unread:
			s.cancel(errRevoked)
			return
		}
	}
}

// sleep waits d; false when the session ended meanwhile.
func (s *session) sleep(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-s.ctx.Done():
		return false
	}
}

// order records a command's outcome. An error answer is not proof of failure:
// what the TV does next is.
func (s *session) order(err error) error {
	if delivered(err) {
		s.unsure = time.Now()
	}
	return err
}

// play starts the file and follows it; the error is why it ended.
func (s *session) play() error {
	r, err := s.begin()
	if err != nil {
		return err
	}
	if s.req.Position > minSeek {
		s.seekStart() // still starting meanwhile: zero is not where the viewer is
	} else {
		s.observe(r)
	}
	return s.follow()
}

// begin gets the TV to play our URL with a moving position.
func (s *session) begin() (reading, error) {
	c, t := s.m.cfg.Client, s.m.cfg.Timing
	ctx, cancel := context.WithTimeout(s.ctx, t.Start)
	defer cancel()
	ep, location, err := c.Find(ctx, s.req.Device)
	if err != nil {
		return reading{}, errNoAnswer
	}
	if ep.UDN != s.req.Device.UDN {
		return reading{}, errIdentity
	}
	if location != s.req.Device.Location {
		s.remember(ctx, location)
	}
	s.setControl(ep.ControlURL)
	meta := metadata{title: s.snapshot().Title, mime: mimeByExt[s.ext], uri: s.videoURL(), size: s.file.Size}
	if len(s.req.Subtitle) > 0 {
		meta.subtitle = s.mediaURL(subtitleName)
	}
	if err := s.order(c.setURI(ctx, s.controlURL(), meta.uri, meta.didl())); err != nil && !delivered(err) {
		return reading{}, errNoAnswer
	}
	_ = s.order(c.play(ctx, s.controlURL()))
	return s.awaitPicture(ctx)
}

// remember keeps the TV's new address for the next time. Failing that, this
// session plays all the same, so a stuck database may not use up its time.
func (s *session) remember(ctx context.Context, location string) {
	d := s.req.Device
	slog.Info("cast: the TV moved to another port", "device", d.ID, "from", d.Location, "to", location)
	if s.m.cfg.Moved == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, s.m.cfg.Timing.Save)
	defer cancel()
	if err := s.m.cfg.Moved(ctx, d, location); err != nil {
		slog.Warn("cast: the TV's new address was not saved", "device", d.ID, "err", err)
	}
}

// awaitPicture waits for PLAYING with an advancing position: a TV that cannot
// decode the file also says PLAYING, and stays at zero.
func (s *session) awaitPicture(ctx context.Context) (reading, error) {
	c, t := s.m.cfg.Client, s.m.cfg.Timing
	p := prodder{asked: time.Now()}
	first := -1.0
	for {
		r, err := c.read(ctx, s.controlURL())
		if err == nil && r.uri == s.videoURL() {
			if advanced(&first, r) {
				return r, nil
			}
			s.prod(ctx, &p, r)
		}
		if ctx.Err() != nil {
			return reading{}, errNotPlaying
		}
		if !s.sleep(t.Poll / 2) {
			return reading{}, errNotPlaying // the cause that ended s.ctx wins
		}
	}
}

const maxNudges = 3

// prodder is what was already done to a TV that does not start.
type prodder struct {
	asked  time.Time
	resent bool
	nudges int
}

// prod insists with a TV that holds our URL without playing it. One that is
// still stopped gets Play once more. One that says PLAYING (or was left paused)
// at zero gets a pause and a play: an LG webOS 3.5 shows the first frame and
// hangs there on every video after the first, until that is done.
func (s *session) prod(ctx context.Context, p *prodder, r reading) {
	c, t, waited := s.m.cfg.Client, s.m.cfg.Timing, time.Since(p.asked)
	switch {
	case r.idle() && !p.resent && waited > t.Resend:
		p.resent = true
	case (r.state == tvPlaying || r.state == tvPaused) && r.position <= 0 && p.nudges < maxNudges && waited > t.Nudge:
		p.nudges++
		_ = s.order(c.pause(ctx, s.controlURL()))
		p.asked = time.Now()
		if !s.sleep(t.Poll / 2) {
			return
		}
		// Somebody may have used the TV meanwhile.
		if now, err := c.read(ctx, s.controlURL()); err == nil && (now.idle() || now.uri != s.videoURL()) {
			return
		}
	default:
		return
	}
	p.asked = time.Now()
	_ = s.order(c.play(ctx, s.controlURL()))
}

// advanced reports a position past the first one seen while playing.
func advanced(first *float64, r reading) bool {
	if r.state != tvPlaying || r.position <= 0 {
		return false
	}
	if *first < 0 {
		*first = r.position
	}
	return r.position > *first
}

// seekStart moves to the position asked. Failing that, the film goes on from
// where the TV is, and the client is told.
func (s *session) seekStart() {
	c, t := s.m.cfg.Client, s.m.cfg.Timing
	_ = s.order(c.seek(s.ctx, s.controlURL(), s.req.Position))
	for deadline := time.Now().Add(t.Start / 2); time.Now().Before(deadline); {
		r, err := c.read(s.ctx, s.controlURL())
		if err == nil && r.uri == s.videoURL() && math.Abs(r.position-s.req.Position) <= seekSlack {
			s.observe(r)
			return
		}
		if !s.sleep(t.Poll / 2) {
			return
		}
	}
	s.update(func(v *View) { v.Notice = NoticeSeek })
}

// observe records a reading that is about our video. A TV that stops reports
// position zero: only a real position is kept.
func (s *session) observe(r reading) {
	s.update(func(v *View) {
		if r.position > 0 {
			v.Position = r.position
		}
		if r.duration > 0 {
			v.Duration = r.duration
		}
		switch r.state {
		case tvPlaying:
			v.State = StatePlaying
		case tvPaused:
			v.State = StatePaused
		}
	})
}

// settle runs after the session ended: tells the TV to stop if it still holds
// our (now dead) URL, and keeps the TV reserved until it is quiet and any
// command without a conclusive answer is old enough not to hit the next one.
func (s *session) settle() {
	if s.controlURL() == "" {
		return // never commanded
	}
	t := s.m.cfg.Timing
	quiet := 0
	var told time.Time
	for deadline := time.Now().Add(t.Free); time.Now().Before(deadline); {
		r, err := s.m.cfg.Client.read(s.m.base, s.controlURL())
		known := err == nil && !r.unknown()
		if known && (r.idle() || r.uri != s.videoURL()) {
			quiet++
		} else {
			quiet = 0
			s.hush(known, &told)
		}
		if s.m.isClosing() || quiet >= strikes && time.Since(s.unsure) > t.Quarantine {
			return
		}
		select {
		case <-time.After(t.Poll):
		case <-s.m.base.Done():
			return
		}
	}
}

// hush tells the TV to stop. Holding our URL, it is told again now and then.
// When what it holds is unknown, only once, and never if the last thing known
// is that somebody else took it over.
func (s *session) hush(ours bool, told *time.Time) {
	again := ours && time.Since(*told) > 5*s.m.cfg.Timing.Poll
	blind := !ours && told.IsZero() && s.snapshot().Reason != errOtherMedia.Error()
	if again || blind {
		*told = time.Now()
		_ = s.order(s.m.cfg.Client.stop(s.m.base, s.controlURL()))
	}
}
