package torrenttotals

import (
	"context"
	"errors"
	"maps"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/lgldsilva/jackui/internal/streamer"
)

type fakeHandle struct{ c streamer.TransferCounters }

func (h *fakeHandle) Counters() streamer.TransferCounters { return h.c }

type fakeStore struct {
	mu       sync.Mutex // guards writes
	writes   [][]Delta
	err      error
	finished map[string]bool
	stored   map[string]Totals
}

func (f *fakeStore) Get(context.Context, []string) (map[string]Totals, error) {
	out := map[string]Totals{}
	maps.Copy(out, f.stored)
	return out, f.err
}

func (f *fakeStore) Add(_ context.Context, d []Delta) error {
	if f.err != nil {
		return f.err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes = append(f.writes, d)
	return nil
}

func (f *fakeStore) Finished(context.Context, []string) (map[string]bool, error) {
	return f.finished, f.err
}

func (f *fakeStore) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.writes)
}

// sum adds up everything written for hash.
func (f *fakeStore) sum(hash string) (out Delta) {
	for _, w := range f.writes {
		for _, d := range w {
			if d.InfoHash != hash {
				continue
			}
			out.Downloaded += d.Downloaded
			out.Uploaded += d.Uploaded
			out.ActiveSeconds += d.ActiveSeconds
			out.SeedingSeconds += d.SeedingSeconds
			out.LastActivityAt, out.SeenCompleteAt = d.LastActivityAt, d.SeenCompleteAt
		}
	}
	return out
}

type bench struct {
	r      *Recorder
	store  *fakeStore
	loaded map[string]Loaded
	clock  time.Time
}

func newBench() *bench {
	b := &bench{store: &fakeStore{}, loaded: map[string]Loaded{}, clock: time.Unix(1000, 0)}
	b.r = NewRecorder(func() map[string]Loaded { return maps.Clone(b.loaded) }, b.store)
	b.r.now = func() time.Time { return b.clock }
	return b
}

func (b *bench) step(d time.Duration) {
	b.clock = b.clock.Add(d)
	b.r.sample(context.Background())
}

func (b *bench) flush(all bool) { b.r.flush(context.Background(), all) }

func TestRecorderWritesDeltas(t *testing.T) {
	b := newBench()
	h := &fakeHandle{streamer.TransferCounters{Downloaded: 100, Pieces: 4}}
	b.loaded[hashA] = Loaded{Handle: h}
	b.step(0)
	h.c.Downloaded, h.c.Uploaded = 150, 7
	b.step(90 * time.Second)
	active := b.clock
	b.step(30 * time.Second)
	b.flush(true)
	want := Delta{InfoHash: hashA, Downloaded: 150, Uploaded: 7, ActiveSeconds: 120, LastActivityAt: active}
	if got := b.store.writes[0][0]; got != want {
		t.Fatalf("first write = %+v, want %+v", got, want)
	}
	h.c.Uploaded = 10
	b.step(1500 * time.Millisecond)
	b.flush(true)
	b.step(500 * time.Millisecond)
	b.flush(true)
	got := b.store.sum(hashA)
	if got.Downloaded != 150 || got.Uploaded != 10 || got.ActiveSeconds != 122 {
		t.Errorf("sum = %+v, want 150/10 and 122 s (fractions carried)", got)
	}
}

// Dropped between two samples: the final counters are still read and written.
func TestRecorderKeepsWhatADropLeft(t *testing.T) {
	b := newBench()
	h := &fakeHandle{streamer.TransferCounters{Downloaded: 100}}
	b.loaded[hashA] = Loaded{Handle: h}
	b.step(0)
	b.loaded[hashB] = Loaded{Handle: &fakeHandle{}}
	h.c.Downloaded = 130
	delete(b.loaded, hashA)
	b.step(time.Minute)
	b.flush(false)
	if got := b.store.sum(hashA).Downloaded; got != 130 {
		t.Errorf("downloaded = %d, want 130", got)
	}
	if len(b.store.writes) != 1 || len(b.store.writes[0]) != 1 {
		t.Errorf("only the dropped torrent is written early, got %+v", b.store.writes)
	}
	if _, ok := b.r.torrents[hashA]; ok {
		t.Error("a dropped torrent must be forgotten once written")
	}
}

// Dropped and opened again between two samples: both openings count.
func TestRecorderReopenedTorrent(t *testing.T) {
	b := newBench()
	first := &fakeHandle{streamer.TransferCounters{Uploaded: 40}}
	b.loaded[hashA] = Loaded{Handle: first}
	b.step(0)
	first.c.Uploaded = 50
	b.loaded[hashA] = Loaded{Handle: &fakeHandle{streamer.TransferCounters{Uploaded: 60}}}
	b.step(time.Minute)
	b.flush(true)
	if got := b.store.sum(hashA).Uploaded; got != 110 {
		t.Errorf("uploaded = %d, want 50 + 60", got)
	}
}

func TestRecorderKeepsMeasurementsWhenAWriteFails(t *testing.T) {
	b := newBench()
	h := &fakeHandle{streamer.TransferCounters{Downloaded: 5}}
	b.loaded[hashA] = Loaded{Handle: h}
	b.step(0)
	b.store.err = errors.New("down")
	b.flush(true)
	delete(b.loaded, hashA)
	b.step(time.Minute)
	b.flush(true)
	b.store.err = nil
	b.flush(false)
	if got := b.store.sum(hashA).Downloaded; got != 5 {
		t.Errorf("downloaded = %d, want 5", got)
	}
}

func TestRecorderTimes(t *testing.T) {
	whole := streamer.TransferCounters{Pieces: 2, PiecesHave: 2}
	part := streamer.TransferCounters{Pieces: 2, PiecesHave: 1}
	seeds := part
	seeds.ConnectedSeeds = 1
	cases := map[string]struct {
		c                streamer.TransferCounters
		paused, finished bool
		active, seeding  int64
		seenComplete     bool
	}{
		"downloading":       {c: part, active: 60},
		"with a seed":       {c: seeds, active: 60, seenComplete: true},
		"whole":             {c: whole, active: 60, seeding: 60, seenComplete: true},
		"picked files done": {c: part, finished: true, active: 60, seeding: 60},
		"paused":            {c: whole, paused: true, seenComplete: true},
		"no metadata":       {active: 60},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			b := newBench()
			b.store.finished = map[string]bool{hashA: tc.finished}
			b.loaded[hashA] = Loaded{Handle: &fakeHandle{tc.c}, Paused: tc.paused}
			b.step(0)
			b.step(time.Minute)
			b.flush(true)
			got := b.store.sum(hashA)
			if got.ActiveSeconds != tc.active || got.SeedingSeconds != tc.seeding {
				t.Errorf("active/seeding = %d/%d, want %d/%d", got.ActiveSeconds, got.SeedingSeconds, tc.active, tc.seeding)
			}
			if !got.SeenCompleteAt.IsZero() != tc.seenComplete {
				t.Errorf("seen complete = %v, want seen=%v", got.SeenCompleteAt, tc.seenComplete)
			}
			if !got.LastActivityAt.IsZero() {
				t.Errorf("no byte moved, last activity = %v", got.LastActivityAt)
			}
		})
	}
}

// Run writes every FlushEvery, and the rest when it stops.
func TestRunCadenceAndFinalFlush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &fakeStore{}
		h := &fakeHandle{streamer.TransferCounters{Downloaded: 1}}
		r := NewRecorder(func() map[string]Loaded { return map[string]Loaded{hashA: {Handle: h}} }, store)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { r.Run(ctx); close(done) }()
		time.Sleep(FlushEvery - time.Second)
		synctest.Wait()
		if n := store.count(); n != 0 {
			t.Errorf("%d writes before FlushEvery", n)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if n := store.count(); n != 1 {
			t.Fatalf("writes after FlushEvery = %d, want 1", n)
		}
		h.c.Downloaded = 9
		cancel()
		<-done
		if got := store.sum(hashA); got.Downloaded != 9 || got.ActiveSeconds != 301 {
			t.Errorf("after stop = %+v, want every byte and second written", got)
		}
	})
}
