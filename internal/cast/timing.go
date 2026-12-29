package cast

import "time"

// Timing bounds a session. The zero value of a field takes the default.
type Timing struct {
	Poll       time.Duration // between two readings of the TV
	Start      time.Duration // from the first command to a moving picture
	Resend     time.Duration // a TV still stopped after Play is asked once more
	Nudge      time.Duration // a TV at zero while "playing" gets a pause and a play
	Quarantine time.Duration // after a command whose outcome is unknown
	Free       time.Duration // at most this long to see the TV quiet
	Lost       time.Duration // without an answer
	Stalled    time.Duration // playing without advancing
	Paused     time.Duration
	Unread     time.Duration // permission not readable
	Save       time.Duration // to save the address of a TV that moved
	Keep       time.Duration // an ended session stays readable
}

func (t Timing) withDefaults() Timing {
	for _, f := range []struct {
		v   *time.Duration
		def time.Duration
	}{
		{&t.Poll, 2 * time.Second}, {&t.Start, time.Minute}, {&t.Resend, 5 * time.Second},
		{&t.Nudge, 8 * time.Second}, {&t.Quarantine, 45 * time.Second}, {&t.Free, 5 * time.Minute}, {&t.Lost, 2 * time.Minute},
		{&t.Stalled, 3 * time.Minute}, {&t.Paused, time.Hour}, {&t.Unread, 10 * time.Second},
		{&t.Save, 3 * time.Second}, {&t.Keep, 10 * time.Minute},
	} {
		if *f.v <= 0 {
			*f.v = f.def
		}
	}
	return t
}
