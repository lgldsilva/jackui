package cast

import (
	"context"
	"time"
)

// follower judges consecutive readings of a playing TV.
type follower struct {
	answered time.Time // last answer
	moved    time.Time // last change of position, or of anything but playing
	paused   time.Time // zero while not paused
	position float64
	idle     int
	foreign  int
}

// follow obeys commands and watches the TV until the session ends.
func (s *session) follow() error {
	c, t := s.m.cfg.Client, s.m.cfg.Timing
	now := time.Now()
	f := follower{answered: now, moved: now}
	tick := time.NewTicker(t.Poll)
	defer tick.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return context.Cause(s.ctx)
		case cmd := <-s.commands:
			s.obey(cmd)
			f.moved = time.Now()
			tick.Reset(t.Poll) // give the TV time to obey before judging it
			continue
		case <-tick.C:
		}
		r, err := c.read(s.ctx, s.controlURL())
		if err == nil && r.uri == s.videoURL() {
			s.observe(r)
		}
		if err := s.judge(&f, r, err, time.Now()); err != nil {
			return err
		}
		tick.Reset(t.Poll) // a slow answer must not make two readings adjacent
	}
}

func (s *session) obey(cmd command) {
	c := s.m.cfg.Client
	switch cmd.action {
	case ActionPause:
		_ = s.order(c.pause(s.ctx, s.controlURL()))
	case ActionResume:
		_ = s.order(c.play(s.ctx, s.controlURL()))
	case ActionSeek:
		s.update(func(v *View) { v.Notice = "" })
		_ = s.order(c.seek(s.ctx, s.controlURL(), cmd.position))
	}
}

// judge decides whether a reading ends the session.
func (s *session) judge(f *follower, r reading, err error, now time.Time) error {
	t := s.m.cfg.Timing
	if err != nil || r.unknown() {
		if now.Sub(f.answered) > t.Lost {
			return errLost
		}
		return nil
	}
	f.answered = now
	ours := r.uri == s.videoURL()
	f.count(ours, r.idle())
	switch {
	case f.idle >= strikes:
		return s.stoppedReason()
	case f.foreign >= strikes:
		return errOtherMedia
	case !ours:
		return nil
	}
	return f.timeouts(r, t, now)
}

func (f *follower) count(ours, idle bool) {
	switch {
	case idle: // some TVs forget the URL once stopped
		f.idle, f.foreign = f.idle+1, 0
	case !ours:
		f.idle, f.foreign = 0, f.foreign+1
	default:
		f.idle, f.foreign = 0, 0
	}
}

func (f *follower) timeouts(r reading, t Timing, now time.Time) error {
	if r.state != tvPaused {
		f.paused = time.Time{}
	} else if f.paused.IsZero() {
		f.paused = now
	}
	if r.state == tvPaused || r.position != f.position {
		f.moved, f.position = now, r.position
	}
	switch {
	case !f.paused.IsZero() && now.Sub(f.paused) > t.Paused:
		return errPausedLong
	case now.Sub(f.moved) > t.Stalled:
		return errStalled
	}
	return nil
}

// stoppedReason tells the end of the film from a stop on the remote: the TV
// reports both the same way.
func (s *session) stoppedReason() error {
	v := s.snapshot()
	if v.Duration > 0 && v.Position >= v.Duration*finishedShare {
		return errFinished
	}
	return errTVStopped
}
