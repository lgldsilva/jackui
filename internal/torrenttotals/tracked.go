package torrenttotals

import (
	"time"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// maxTrail bounds the looks kept while the database cannot say whether a
// torrent has a download row.
const maxTrail = 24

// look is one reading of a torrent's counters.
type look struct {
	at       time.Time
	counters streamer.TransferCounters
	running  bool
	covered  bool // all pieces of at least one finished selection were present
	// opened marks the first look at an opening of the torrent, which was not
	// there yet at absentAt: its counters started at 0 after that.
	opened   bool
	absentAt time.Time
	// closed marks the final reading of a dropped torrent.
	closed bool
}

// tracked is what is known of one torrent and not written yet. Nothing from
// before its oldest download row existed is ever counted: whoever used the
// torrent then may be somebody else.
type tracked struct {
	handle Handle // nil once dropped
	trail  []look // not measured yet, oldest first

	row        Row           // zero: no download row known
	born       time.Time     // when the row was created, on this node's clock
	clockAhead time.Duration // this node's clock minus the database's

	since      time.Time // what is below began here; zero: not measuring yet
	last       streamer.TransferCounters
	lastAt     time.Time
	down, up   int64
	active     time.Duration
	seeding    time.Duration
	activityAt time.Time
	completeAt time.Time
}

func (t *tracked) see(l look) {
	if len(t.trail) >= maxTrail {
		t.trail = append(t.trail[:0], t.trail[1:]...)
	}
	t.trail = append(t.trail, l)
}

// settle takes in the torrent's download row (found: whether it has one) as
// the database told it at now, and measures the trail.
func (t *tracked) settle(row Row, found bool, now time.Time) {
	if !found {
		*t = tracked{handle: t.handle}
		return
	}
	if row.Since.After(t.row.Since) {
		*t = tracked{handle: t.handle, trail: t.trail}
	}
	t.row, t.born = row, now.Add(-row.Age)
	t.clockAhead = t.born.Sub(row.Since)
	t.measureTrail()
}

func (t *tracked) measureTrail() {
	for _, l := range t.trail {
		switch {
		case t.since.IsZero():
			if !t.begin(l) {
				continue
			}
		case l.opened:
			// When it was opened is unknown, so the time before is not counted.
			t.last, t.lastAt = streamer.TransferCounters{}, l.at
		}
		t.measure(l)
	}
	t.trail = nil
}

// begin starts measuring at l; false when l precedes the download row. What an
// opening moved before l counts only when it was opened after the row.
func (t *tracked) begin(l look) bool {
	if l.at.Before(t.born) {
		return false
	}
	t.since, t.last, t.lastAt = l.at, l.counters, l.at
	if l.opened && !l.absentAt.Before(t.born) {
		t.since, t.last = l.absentAt, streamer.TransferCounters{}
	}
	return true
}

func (t *tracked) measure(l look) {
	t.addBytes(l.counters, l.at)
	if l.closed {
		return
	}
	elapsed := l.at.Sub(t.lastAt)
	t.lastAt = l.at
	if l.running {
		t.active += elapsed
		selected := t.row.SelectedBytes
		if l.counters.Complete() || (l.covered && t.row.Finished && selected > 0 && l.counters.HeldBytes >= selected) {
			t.seeding += elapsed
		}
	}
	if l.counters.Complete() || l.counters.ConnectedSeeds > 0 {
		t.completeAt = l.at
	}
}

func (t *tracked) addBytes(c streamer.TransferCounters, at time.Time) {
	down, up := max(c.Downloaded-t.last.Downloaded, 0), max(c.Uploaded-t.last.Uploaded, 0)
	t.last = c
	if down == 0 && up == 0 {
		return
	}
	t.down += down
	t.up += up
	t.activityAt = at
}

// delta is what there is to write; false when that is nothing.
func (t *tracked) delta(hash string) (Delta, bool) {
	d := Delta{InfoHash: hash, Downloaded: t.down, Uploaded: t.up,
		ActiveSeconds: int64(t.active / time.Second), SeedingSeconds: int64(t.seeding / time.Second),
		LastActivityAt: t.dbTime(t.activityAt), SeenCompleteAt: t.dbTime(t.completeAt)}
	some := d != Delta{InfoHash: hash}
	d.Since, d.RowSince = t.dbTime(t.since), t.row.Since
	return d, some
}

// dbTime is at on the database's clock, never before the download row.
func (t *tracked) dbTime(at time.Time) time.Time {
	if at.IsZero() {
		return at
	}
	if at = at.Add(-t.clockAhead); at.Before(t.row.Since) {
		return t.row.Since
	}
	return at
}

// written forgets what d said. The fractions of a second d left out stay.
func (t *tracked) written(d Delta) {
	t.down, t.up = 0, 0
	t.active -= time.Duration(d.ActiveSeconds) * time.Second
	t.seeding -= time.Duration(d.SeedingSeconds) * time.Second
	t.activityAt, t.completeAt = time.Time{}, time.Time{}
	t.since = t.lastAt
}
