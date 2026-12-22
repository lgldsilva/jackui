package torrenttotals

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/lgldsilva/jackui/internal/streamer"
)

const (
	// SampleEvery is how often the loaded torrents are measured: the precision
	// of the times and how long a dropped torrent's handle is kept.
	SampleEvery = time.Minute
	// FlushEvery is how often the measurements are written, so what a crash
	// loses. A dropped torrent is written at the next sample and a clean stop
	// writes everything.
	FlushEvery = 5 * time.Minute

	// dbTimeout bounds each statement: a clean stop runs two of them inside
	// the shutdown budget.
	dbTimeout = 3 * time.Second
)

// Handle is one opening of a torrent (streamer.TorrentHandle). Comparable.
type Handle interface {
	Counters() streamer.TransferCounters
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
	Get(ctx context.Context, hashes []string) (map[string]Totals, error)
	Finished(ctx context.Context, hashes []string) (map[string]bool, error)
}

// tracked is what is known of one torrent and not written yet.
type tracked struct {
	handle     Handle    // nil once dropped
	since      time.Time // first seen
	sampledAt  time.Time
	last       streamer.TransferCounters // at sampledAt
	down, up   int64
	active     time.Duration
	seeding    time.Duration
	activityAt time.Time
	completeAt time.Time
}

// Recorder measures the loaded torrents and adds what they did to the store.
// It keeps each torrent's handle rather than hooking the places that drop one:
// the counters stay readable after the drop, so the next sample still gets the
// final values, whoever dropped it.
type Recorder struct {
	source Source
	store  totalsStore
	now    func() time.Time

	// mu guards torrents. Never held while reading counters (client lock) or
	// writing to the database.
	mu       sync.Mutex
	torrents map[string]*tracked
	failing  bool
}

// NewRecorder returns a Recorder; Run drives it.
func NewRecorder(source Source, store totalsStore) *Recorder {
	return &Recorder{source: source, store: store, now: time.Now, torrents: map[string]*tracked{}}
}

// Run samples every SampleEvery and writes every FlushEvery until ctx ends,
// then writes what is left. Stop it before the streamer closes.
func (r *Recorder) Run(ctx context.Context) {
	tick := time.NewTicker(SampleEvery)
	defer tick.Stop()
	r.sample(ctx)
	for n := 1; ; n++ {
		select {
		case <-ctx.Done():
			last := context.WithoutCancel(ctx)
			r.sample(last)
			r.flush(last, true)
			return
		case <-tick.C:
			r.sample(ctx)
			r.flush(ctx, n%int(FlushEvery/SampleEvery) == 0)
		}
	}
}

// reading is one handle's counters, taken outside r.mu.
type reading struct {
	hash     string
	handle   Handle
	counters streamer.TransferCounters
}

// sample measures every loaded torrent, and one last time those dropped or
// opened anew since the previous sample.
func (r *Recorder) sample(ctx context.Context) {
	loaded := r.source()
	var gone, live []reading
	for h, handle := range r.handles() {
		if now, ok := loaded[h]; !ok || now.Handle != handle {
			gone = append(gone, reading{h, handle, handle.Counters()})
		}
	}
	hashes := make([]string, 0, len(loaded))
	for h, l := range loaded {
		live = append(live, reading{h, l.Handle, l.Handle.Counters()})
		hashes = append(hashes, h)
	}
	finished := r.finished(ctx, hashes)

	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, g := range gone {
		t := r.torrents[g.hash]
		t.addBytes(g.counters, now)
		t.handle = nil
	}
	for _, l := range live {
		t := r.torrents[l.hash]
		if t == nil {
			t = &tracked{since: now}
			r.torrents[l.hash] = t
		}
		running := !loaded[l.hash].Paused
		t.observe(l, now, running, running && (l.counters.Complete() || finished[l.hash]))
	}
}

func (r *Recorder) handles() map[string]Handle {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]Handle, len(r.torrents))
	for h, t := range r.torrents {
		if t.handle != nil {
			out[h] = t.handle
		}
	}
	return out
}

// finished is best effort: without the answer (nil), only whole torrents count
// as seeding.
func (r *Recorder) finished(ctx context.Context, hashes []string) map[string]bool {
	if len(hashes) == 0 {
		return nil
	}
	qctx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	out, _ := r.store.Finished(qctx, hashes)
	return out
}

func (t *tracked) observe(l reading, now time.Time, running, seeding bool) {
	if t.handle != l.handle {
		// Opened since the last sample: its counters started at 0. The time
		// before this sample is unknown and not counted.
		t.handle, t.last, t.sampledAt = l.handle, streamer.TransferCounters{}, now
	}
	elapsed := now.Sub(t.sampledAt)
	t.addBytes(l.counters, now)
	t.sampledAt = now
	if running {
		t.active += elapsed
	}
	if seeding {
		t.seeding += elapsed
	}
	if l.counters.Complete() || l.counters.ConnectedSeeds > 0 {
		t.completeAt = now
	}
}

func (t *tracked) addBytes(c streamer.TransferCounters, now time.Time) {
	down, up := max(c.Downloaded-t.last.Downloaded, 0), max(c.Uploaded-t.last.Uploaded, 0)
	t.last = c
	if down == 0 && up == 0 {
		return
	}
	t.down += down
	t.up += up
	t.activityAt = now
}

func (t *tracked) delta(hash string) Delta {
	return Delta{InfoHash: hash, Downloaded: t.down, Uploaded: t.up,
		ActiveSeconds: int64(t.active / time.Second), SeedingSeconds: int64(t.seeding / time.Second),
		LastActivityAt: t.activityAt, SeenCompleteAt: t.completeAt}
}

// flush writes the measurements of every torrent, or only of the dropped ones,
// and forgets what was written. A failed write keeps everything for the next.
func (r *Recorder) flush(ctx context.Context, all bool) {
	deltas := r.pending(all)
	if len(deltas) > 0 {
		wctx, cancel := context.WithTimeout(ctx, dbTimeout)
		err := r.store.Add(wctx, deltas)
		cancel()
		r.logFailure(ctx, err)
		if err != nil {
			return
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range deltas {
		// Only this goroutine measures, so nothing was added meanwhile.
		t := r.torrents[d.InfoHash]
		t.down, t.up = 0, 0
		t.active -= time.Duration(d.ActiveSeconds) * time.Second
		t.seeding -= time.Duration(d.SeedingSeconds) * time.Second
		if t.handle == nil {
			delete(r.torrents, d.InfoHash)
		}
	}
}

func (r *Recorder) pending(all bool) []Delta {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Delta
	for h, t := range r.torrents {
		if all || t.handle == nil {
			out = append(out, t.delta(h))
		}
	}
	return out
}

// logFailure reports the first of a run of failed writes (an edge on a
// read-only standby fails them all until the primary is back).
func (r *Recorder) logFailure(ctx context.Context, err error) {
	if err != nil && !r.failing && ctx.Err() == nil {
		slog.Warn("torrent totals: write failed, keeping the measurements in memory", "err", err)
	}
	r.failing = err != nil
}
