package torrenttotals

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/lgldsilva/jackui/internal/streamer"
)

const (
	// LookEvery is how often the counters of a torrent without a known download
	// row are read. Only what follows the row counts, so this is how much of a
	// download's beginning is missed when the torrent was already open.
	LookEvery = 5 * time.Second
	// SampleEvery is how often the loaded torrents are measured: the precision
	// of the times and how long a dropped torrent's handle is kept.
	SampleEvery = time.Minute
	// FlushEvery is how often the measurements are written, so what a crash
	// loses. A dropped torrent is written at the next sample and a clean stop
	// writes everything.
	FlushEvery = 5 * time.Minute

	// A clean stop may find a write under way, then reads the rows and writes
	// once more: 2*writeTimeout + rowsTimeout must fit the shutdown budget.
	writeTimeout = 2500 * time.Millisecond
	rowsTimeout  = 1500 * time.Millisecond
)

// Handle is one opening of a torrent (streamer.TorrentHandle). Comparable.
type Handle interface {
	Counters() streamer.TransferCounters
	CoversSelection([][]int) bool
}

// Loaded is a torrent the client holds right now.
type Loaded struct {
	Handle Handle
	Paused bool
}

// Source lists the loaded torrents by info hash (lowercase hex).
type Source func() map[string]Loaded

// FromStreamer is the Source of a live streamer.
func FromStreamer(s *streamer.Streamer) Source {
	return func() map[string]Loaded {
		live := s.LoadedTorrents()
		out := make(map[string]Loaded, len(live))
		for h, t := range live {
			out[h] = Loaded{Handle: t.Handle, Paused: t.Paused}
		}
		return out
	}
}

type totalsStore interface {
	Add(ctx context.Context, deltas []Delta) error
	Get(ctx context.Context, asked []Asked) (map[Asked]Stored, error)
	Rows(ctx context.Context, hashes []string) (map[string]Row, error)
}

// Recorder measures the loaded torrents and adds what they did to the store.
// It keeps each torrent's handle rather than hooking the places that drop one:
// the counters stay readable after the drop, so the next sample still gets the
// final values, whoever dropped it. A torrent opened and dropped between two
// looks is never seen: what it moved is not counted.
type Recorder struct {
	source Source
	store  totalsStore
	now    func() time.Time

	// mu guards torrents. Never held while reading counters (client lock) or
	// using the database.
	mu        sync.Mutex
	flushDone chan struct{} // latest write, closed after memory catches up
	torrents  map[string]*tracked
	lookedAt  time.Time // when the source was last listed
	failing   bool
}

// processStart: no torrent of this process was open before it.
var processStart = time.Now()

// NewRecorder returns a Recorder; Run drives it.
func NewRecorder(source Source, store totalsStore) *Recorder {
	return &Recorder{source: source, store: store, now: time.Now, torrents: map[string]*tracked{}, lookedAt: processStart}
}

// Run samples every SampleEvery and writes every FlushEvery until ctx ends,
// then writes what is left. Stop it before the streamer closes.
func (r *Recorder) Run(ctx context.Context) {
	tick := time.NewTicker(LookEvery)
	defer tick.Stop()
	// A write cut short may still have been committed, and would be repeated.
	whole := context.WithoutCancel(ctx)
	r.sample(ctx)
	for n := 1; ; n++ {
		select {
		case <-ctx.Done():
			r.sample(whole)
			r.flush(whole, true)
			return
		case <-tick.C:
			if n%int(SampleEvery/LookEvery) != 0 {
				r.look(false)
				continue
			}
			r.sample(ctx)
			r.flush(whole, n%int(FlushEvery/LookEvery) == 0)
		}
	}
}

// reading is one handle's counters, taken outside r.mu.
type reading struct {
	hash   string
	handle Handle
	look   look
}

// look reads the counters of the loaded torrents, and one last time of those
// dropped or opened anew since the previous look. Unless all, it leaves out
// those that a sample is enough for.
func (r *Recorder) look(all bool) []reading {
	at := r.now()
	loaded := r.source()
	known, measuring := r.handles()
	var seen []reading
	for h, handle := range known {
		if now, ok := loaded[h]; !ok || now.Handle != handle {
			seen = append(seen, reading{h, nil, look{counters: handle.Counters(), closed: true}})
		}
	}
	for h, l := range loaded {
		opened := known[h] != l.Handle
		if all || opened || !measuring[h] {
			seen = append(seen, reading{h, l.Handle, look{counters: l.Handle.Counters(), running: !l.Paused, opened: opened}})
		}
	}
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range seen {
		t := r.torrents[s.hash]
		if t == nil {
			t = &tracked{}
			r.torrents[s.hash] = t
		}
		s.look.at, s.look.absentAt = now, r.lookedAt
		t.handle = s.handle
		t.see(s.look)
	}
	r.lookedAt = at
	return seen
}

// handles returns the open handles, and which torrents are being measured.
func (r *Recorder) handles() (open map[string]Handle, measuring map[string]bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	open, measuring = make(map[string]Handle, len(r.torrents)), make(map[string]bool, len(r.torrents))
	for h, t := range r.torrents {
		if t.handle != nil {
			open[h] = t.handle
		}
		measuring[h] = !t.since.IsZero()
	}
	return open, measuring
}

// sample measures every torrent some download row refers to.
func (r *Recorder) sample(ctx context.Context) {
	seen := r.look(true)
	rows, err := r.rows(ctx)
	covered := make(map[string]bool)
	for _, s := range seen {
		row := rows[s.hash]
		if s.look.running && !s.look.counters.Complete() && row.Finished && row.SelectedBytes > 0 && s.look.counters.HeldBytes >= row.SelectedBytes {
			covered[s.hash] = s.handle.CoversSelection(row.Selections)
		}
	}
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	for h, t := range r.torrents {
		if err != nil {
			// Torrents without a known row wait; Add checks the others again.
			if !t.since.IsZero() {
				t.measureTrail()
			}
			continue
		}
		row, found := rows[h]
		// The proof only belongs to this look, never to a previous opening.
		if covered[h] {
			t.trail[len(t.trail)-1].covered = true
		}
		row.Selections = nil
		t.settle(row, found, now)
		if t.handle == nil && !found {
			delete(r.torrents, h)
		}
	}
}

func (r *Recorder) rows(ctx context.Context) (map[string]Row, error) {
	r.mu.Lock()
	hashes := slices.Collect(maps.Keys(r.torrents))
	r.mu.Unlock()
	if len(hashes) == 0 {
		return nil, nil
	}
	qctx, cancel := context.WithTimeout(ctx, rowsTimeout)
	defer cancel()
	return r.store.Rows(qctx, hashes)
}

// flush writes the measurements of every torrent, or only of the dropped ones,
// and forgets what was written. A failed write keeps everything for the next.
func (r *Recorder) flush(ctx context.Context, all bool) {
	deltas := r.pending(all)
	if all || len(deltas) > 0 {
		done := make(chan struct{})
		r.mu.Lock()
		r.flushDone = done
		r.mu.Unlock()
		defer close(done)
		wctx, cancel := context.WithTimeout(ctx, writeTimeout)
		err := r.store.Add(wctx, deltas)
		cancel()
		r.logFailure(err)
		if err != nil {
			return
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range deltas {
		// Only this goroutine measures, so nothing was added meanwhile.
		r.torrents[d.InfoHash].written(d)
	}
	for h, t := range r.torrents {
		if t.handle == nil && len(t.trail) == 0 {
			delete(r.torrents, h)
		}
	}
}

func (r *Recorder) pending(all bool) []Delta {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Delta
	for h, t := range r.torrents {
		if !all && t.handle != nil {
			continue
		}
		if d, some := t.delta(h); some {
			out = append(out, d)
		}
	}
	return out
}

// logFailure reports the first of a run of failed writes (an edge on a
// read-only standby fails them all until the primary is back).
func (r *Recorder) logFailure(err error) {
	if err != nil && !r.failing {
		slog.Warn("torrent totals: write failed, keeping the measurements in memory", "err", err)
	}
	r.failing = err != nil
}
