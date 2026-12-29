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

func (h *fakeHandle) CoversSelection(files [][]int) bool {
	return len(files) == 1 && len(files[0]) == 1 && files[0][0] == 0
}

type fakeStore struct {
	mu       sync.Mutex // guards writes
	writes   [][]Delta
	err      error
	rowsErr  error
	stored   map[string]Totals
	finished map[string]bool
	born     map[string]time.Time // default: long ago
	rowless  map[string]bool
	now      func() time.Time
	adding   chan struct{} // when set, Add announces itself and waits
}

func (f *fakeStore) Add(ctx context.Context, d []Delta) error {
	if f.adding != nil {
		f.adding <- struct{}{}
		<-f.adding
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if f.err != nil {
		return f.err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes = append(f.writes, d)
	return nil
}

func (f *fakeStore) Get(_ context.Context, asked []Asked) (map[Asked]Stored, error) {
	out := map[Asked]Stored{}
	for _, a := range asked {
		tot, written := f.stored[a.InfoHash]
		out[a] = Stored{Totals: tot, Written: written}
	}
	return out, f.err
}

func (f *fakeStore) Rows(_ context.Context, hashes []string) (map[string]Row, error) {
	out := map[string]Row{}
	for _, h := range hashes {
		if f.rowless[h] {
			continue
		}
		born, ok := f.born[h]
		if !ok {
			born = time.Unix(0, 0)
		}
		out[h] = Row{Since: born, Age: f.now().Sub(born), Finished: f.finished[h], SelectedBytes: 100, Selections: [][]int{{0}}}
	}
	return out, f.rowsErr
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
	b.r.lookedAt = b.clock
	b.store.now = b.r.now
	return b
}

func (b *bench) step(d time.Duration) {
	b.clock = b.clock.Add(d)
	b.r.sample(context.Background())
}

// look moves the clock and reads the counters without sampling.
func (b *bench) look(d time.Duration) {
	b.clock = b.clock.Add(d)
	b.r.look(false)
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
	want := Delta{InfoHash: hashA, Downloaded: 150, Uploaded: 7, ActiveSeconds: 120, LastActivityAt: active,
		Since: time.Unix(1000, 0), RowSince: time.Unix(0, 0)}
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

// The torrent was streamed, maybe by somebody else, before it was downloaded.
func TestRecorderIgnoresWhatPrecedesTheRow(t *testing.T) {
	b := newBench()
	h := &fakeHandle{streamer.TransferCounters{Downloaded: 100, Uploaded: 9, ConnectedSeeds: 1}}
	b.loaded[hashA] = Loaded{Handle: h}
	b.store.rowless = map[string]bool{hashA: true}
	b.step(time.Minute)
	b.flush(true)
	if got := b.store.sum(hashA); got != (Delta{}) {
		t.Fatalf("written without a row: %+v", got)
	}
	b.loaded[hashB] = Loaded{Handle: &fakeHandle{}}
	b.store.rowless[hashB] = true
	b.look(time.Second)
	delete(b.loaded, hashB)
	b.step(time.Second)
	if _, ok := b.r.torrents[hashB]; ok {
		t.Error("dropped without a row, so there is nothing to remember")
	}
	h.c = streamer.TransferCounters{Downloaded: 200, Uploaded: 9}
	b.look(5 * time.Second)
	born := b.clock.Add(time.Second)
	b.store.rowless, b.store.born = nil, map[string]time.Time{hashA: born}
	h.c.Downloaded = 230 // from around the row's creation
	b.look(5 * time.Second)
	counting := b.clock
	h.c.Downloaded = 300
	b.step(50 * time.Second)
	b.flush(true)
	want := Delta{InfoHash: hashA, Downloaded: 70, ActiveSeconds: 50, LastActivityAt: b.clock, Since: counting, RowSince: born}
	if got := b.store.writes[1][0]; got != want {
		t.Errorf("first write = %+v\nwant %+v", got, want)
	}
}

// Opened after the row: the opening's bytes count from the first.
func TestRecorderCountsAnOpeningAfterTheRowWhole(t *testing.T) {
	b := newBench()
	b.store.born = map[string]time.Time{hashA: b.clock.Add(time.Second)}
	b.look(2 * time.Second)
	absent := b.clock
	b.loaded[hashA] = Loaded{Handle: &fakeHandle{streamer.TransferCounters{Downloaded: 40}}}
	b.step(3 * time.Second)
	b.flush(true)
	if got := b.store.sum(hashA); got.Downloaded != 40 || !b.store.writes[0][0].Since.Equal(absent) {
		t.Errorf("got %+v, want 40 bytes since %v", b.store.writes[0], absent)
	}
}

// Opened between two looks and the row created after it: which bytes came first
// is unknown, so none of them counts.
func TestRecorderIgnoresAnOpeningOlderThanTheRow(t *testing.T) {
	b := newBench()
	b.look(time.Second)
	b.store.born = map[string]time.Time{hashA: b.clock.Add(2 * time.Second)}
	b.loaded[hashA] = Loaded{Handle: &fakeHandle{streamer.TransferCounters{Downloaded: 40}}}
	b.step(5 * time.Second)
	b.flush(true)
	if got := b.store.sum(hashA); got != (Delta{}) {
		t.Errorf("got %+v, want nothing", got)
	}
}

// Every row deleted, and one added again before anything was written.
func TestRecorderStartsOverWithNewRows(t *testing.T) {
	b := newBench()
	h := &fakeHandle{streamer.TransferCounters{Uploaded: 100}}
	b.loaded[hashA] = Loaded{Handle: h}
	b.step(0)
	b.step(time.Minute)
	b.store.born = map[string]time.Time{hashA: b.clock.Add(time.Second)}
	h.c.Uploaded = 150
	b.step(time.Minute)
	h.c.Uploaded = 157
	b.step(time.Minute)
	b.flush(true)
	if got := b.store.sum(hashA); got.Uploaded != 7 || got.ActiveSeconds != 60 {
		t.Errorf("got %+v, want only the 7 bytes and 60 s after the new row was seen", got)
	}
}

// Each write says only what is new, and a torrent with nothing new is left out:
// its time would hide another node's.
func TestRecorderLeavesOutWhatHasNothingNew(t *testing.T) {
	b := newBench()
	h := &fakeHandle{streamer.TransferCounters{Uploaded: 3, ConnectedSeeds: 1}}
	b.loaded[hashA] = Loaded{Handle: h, Paused: true}
	b.step(0)
	b.step(time.Minute)
	b.flush(true)
	written := b.clock
	h.c.ConnectedSeeds = 0
	b.step(5 * time.Minute)
	b.flush(true)
	if len(b.store.writes) != 2 || len(b.store.writes[0]) != 1 || len(b.store.writes[1]) != 0 {
		t.Fatalf("writes = %+v, want one delta and then none", b.store.writes)
	}
	h.c.Uploaded = 4
	b.step(time.Minute)
	b.flush(true)
	want := Delta{InfoHash: hashA, Uploaded: 1, LastActivityAt: b.clock, Since: written, RowSince: time.Unix(0, 0)}
	if got := b.store.writes[2][0]; got != want {
		t.Errorf("third write = %+v, want %+v", got, want)
	}
}

// The database's clock dates what is written, whatever this node's says.
func TestRecorderWritesDatabaseTimes(t *testing.T) {
	b := newBench()
	b.store.now = func() time.Time { return b.clock.Add(-time.Hour) }
	b.store.born = map[string]time.Time{hashA: b.clock.Add(-time.Hour - time.Second)}
	b.loaded[hashA] = Loaded{Handle: &fakeHandle{streamer.TransferCounters{Uploaded: 3}}}
	b.step(time.Second)
	b.flush(true)
	for _, l := range b.r.torrents {
		if at := l.dbTime(time.Unix(0, 0)); !at.Equal(l.row.Since) {
			t.Errorf("a time before the row = %v, want the row's", at)
		}
	}
	want := time.Unix(1001, 0).Add(-time.Hour)
	if got := b.store.sum(hashA).LastActivityAt; !got.Equal(want) {
		t.Errorf("last activity = %v, want %v", got, want)
	}
}

// Without the database nothing is known about rows: what was being measured
// goes on, a new torrent waits.
func TestRecorderWithoutRows(t *testing.T) {
	b := newBench()
	a, c := &fakeHandle{}, &fakeHandle{streamer.TransferCounters{Downloaded: 8}}
	b.loaded[hashA] = Loaded{Handle: a}
	b.step(0)
	b.store.rowsErr = errors.New("down")
	b.loaded[hashB] = Loaded{Handle: c}
	a.c.Downloaded = 6
	for range 2 * maxTrail {
		b.step(time.Second)
	}
	b.flush(true)
	if got := b.store.sum(hashA).Downloaded; got != 6 {
		t.Errorf("measured torrent = %d, want 6", got)
	}
	if b.store.sum(hashB) != (Delta{}) || len(b.r.torrents[hashB].trail) != maxTrail {
		t.Error("a torrent whose row is unknown must wait, within bounds")
	}
	b.store.rowsErr = nil
	c.c.Downloaded = 10
	b.step(time.Second)
	b.flush(true)
	if got := b.store.sum(hashB).Downloaded; got != 2 {
		t.Errorf("new torrent = %d, want the 2 bytes since the oldest look kept", got)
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
	part := streamer.TransferCounters{Pieces: 2, PiecesHave: 1, HeldBytes: 100}
	seeds := part
	seeds.ConnectedSeeds = 1
	cases := map[string]struct {
		c                streamer.TransferCounters
		paused, finished bool
		active, seeding  int64
		seenComplete     bool
	}{
		"downloading":           {c: part, active: 60},
		"with a seed":           {c: seeds, active: 60, seenComplete: true},
		"whole":                 {c: whole, active: 60, seeding: 60, seenComplete: true},
		"picked files done":     {c: part, finished: true, active: 60, seeding: 60},
		"finished without data": {c: streamer.TransferCounters{Pieces: 2}, finished: true, active: 60},
		"one byte short":        {c: streamer.TransferCounters{Pieces: 2, PiecesHave: 1, HeldBytes: 99}, finished: true, active: 60},
		"paused":                {c: whole, paused: true, seenComplete: true},
		"no metadata":           {active: 60},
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
		store := &fakeStore{now: time.Now}
		h := &fakeHandle{streamer.TransferCounters{Downloaded: 1}}
		r := NewRecorder(func() map[string]Loaded { return map[string]Loaded{hashA: {Handle: h}} }, store)
		r.lookedAt = time.Now()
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

// The stop comes while a write is under way: that write ends normally, or what
// it committed would be written again.
func TestRunStopDoesNotCutAWriteShort(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &fakeStore{now: time.Now, adding: make(chan struct{})}
		h := &fakeHandle{streamer.TransferCounters{Downloaded: 5}}
		r := NewRecorder(func() map[string]Loaded { return map[string]Loaded{hashA: {Handle: h}} }, store)
		r.lookedAt = time.Now()
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { r.Run(ctx); close(done) }()
		<-store.adding
		cancel()
		store.adding <- struct{}{}
		<-store.adding // the last one
		store.adding <- struct{}{}
		<-done
		if n, got := store.count(), store.sum(hashA).Downloaded; n != 2 || got != 5 {
			t.Errorf("%d writes, %d bytes; want 2 and 5", n, got)
		}
	})
}

func TestStopFitsTheShutdownBudget(t *testing.T) {
	if worst := 2*writeTimeout + rowsTimeout; worst >= 7*time.Second {
		t.Errorf("a stop may take %v", worst)
	}
}
