package downloads

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbutil"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/torrenttest"
	"github.com/lgldsilva/jackui/internal/transfer"
)

func setInitFailures(w *Worker, id, n int) {
	if w.retries.rows == nil {
		w.retries.rows = map[int]*initWait{}
	}
	w.retries.rows[id] = &initWait{failures: n, permanent: n}
}

func failuresOf(w *Worker, id int) int {
	if iw := w.retries.rows[id]; iw != nil {
		return iw.failures
	}
	return 0
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func useFakeClock(w *Worker) *fakeClock {
	c := &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	w.mu.Lock()
	w.retries.now = c.now
	w.mu.Unlock()
	return c
}

var dead = unreachable("timeout waiting for metadata")

// failInits fails one shared init of rows, as its goroutine would.
func failInits(w *Worker, f initFailure, rows ...Download) initOutcome {
	g := Group{Members: rows}
	gen := w.registerGroupPending(g, func() {})
	return w.failInit(withInitGen(context.Background(), gen), rows, f)
}

func statusOf(t *testing.T, s *Store, d Download) string {
	t.Helper()
	got, err := s.Get(context.Background(), d.UserID, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got.Status
}

func wantStatus(t *testing.T, s *Store, d Download, want string) {
	t.Helper()
	if got := statusOf(t, s, d); got != want {
		t.Fatalf("#%d status = %q, want %q", d.ID, got, want)
	}
}

func TestInitWaitAfter(t *testing.T) {
	want := []time.Duration{5 * time.Second, 5 * time.Second, 30 * time.Second, 2 * time.Minute, 10 * time.Minute, 10 * time.Minute}
	for n, d := range want {
		if got := initWaitAfter(n); got != d {
			t.Errorf("after %d failures = %v, want %v", n, got, d)
		}
	}
}

func TestLoadFailure_OnlyTheNetworkIsTransient(t *testing.T) {
	f := newRaceFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, noPeers := f.s.EnsureActive(ctx, "magnet:?xt=urn:btih:"+testHashHex)
	_, malformed := f.s.EnsureActive(context.Background(), "not a torrent")
	for _, c := range []struct {
		err  error
		want bool
	}{
		{noPeers, true},
		{fmt.Errorf("%w from h: HTTP 404", streamer.ErrTorrentFetch), true},
		{context.DeadlineExceeded, true},
		{malformed, false},
		{errDestinationDenied, false},
		{errors.New("anything else"), false},
	} {
		if got := loadFailure(c.err); c.err == nil || got.transient != c.want {
			t.Errorf("%v: transient = %v, want %v", c.err, got.transient, c.want)
		}
	}
}

// The whole life of a failed init through real ticks: queued, not started
// while it waits, started when the wait ends, forgotten on success.
func TestInitRetry_WaitsInTheQueueThenStarts(t *testing.T) {
	f := newRaceFixture(t)
	clock := useFakeClock(f.w)
	d := f.add(t, 1, 0)
	inits := 0
	f.onAccess = func(int) { inits++ }

	if got := failInits(f.w, dead, d); got != initOutcomeRetry {
		t.Fatalf("outcome = %v", got)
	}
	wantStatus(t, f.store, d, StatusQueued)
	f.reconcile(d) // a tick that listed the row before it was requeued
	f.reconcile(d, Download{ID: d.ID, UserID: 1, InfoHash: d.InfoHash, FileIndex: 1})
	clock.advance(5*time.Second - time.Nanosecond)
	f.w.tick()
	f.w.tick()
	f.w.doneWG.Wait()
	wantStatus(t, f.store, d, StatusQueued)
	if inits != 0 {
		t.Fatal("the init started before its wait ended")
	}

	clock.advance(time.Nanosecond)
	f.w.tick() // promotes
	wantStatus(t, f.store, d, StatusDownloading)
	f.w.tick() // starts
	f.w.doneWG.Wait()
	if !f.tracked(d.ID) {
		t.Fatal("not started after the wait")
	}
	if failuresOf(f.w, d.ID) != 0 {
		t.Fatal("a success must forget the failures")
	}
}

// An unreachable torrent is never given up; its owner hears about it once.
func TestInitRetry_UnreachableNeverFails(t *testing.T) {
	f := newRaceFixture(t)
	posts := captureNtfy(t, f.w)
	clock := useFakeClock(f.w)
	d := f.add(t, 1, 0)
	for i, wait := range []time.Duration{5 * time.Second, 30 * time.Second, 2 * time.Minute, 10 * time.Minute, 10 * time.Minute, 10 * time.Minute} {
		failInits(f.w, dead, d)
		clock.advance(wait - time.Nanosecond)
		f.w.applySchedule(f.w.queueSettings())
		wantStatus(t, f.store, d, StatusQueued)
		clock.advance(time.Nanosecond)
		f.w.applySchedule(f.w.queueSettings())
		if got := statusOf(t, f.store, d); got != StatusDownloading {
			t.Fatalf("after failure %d and %v: status %q", i+1, wait, got)
		}
	}
	waitFor(t, "the notification", func() bool { return posts.Load() == 1 })
	time.Sleep(50 * time.Millisecond)
	if n := posts.Load(); n != 1 {
		t.Fatalf("%d notifications, want one", n)
	}
}

// What time cannot fix still ends as failed, once per torrent.
func TestInitRetry_PermanentFailureEndsAsFailed(t *testing.T) {
	f := newRaceFixture(t)
	posts := captureNtfy(t, f.w)
	clock := useFakeClock(f.w)
	a, b := f.add(t, 1, 0), f.add(t, 1, 1)
	for range maxInitRetries - 1 {
		failInits(f.w, loadFailure(errDestinationDenied), a, b)
		wantStatus(t, f.store, a, StatusQueued)
		clock.advance(time.Hour)
		f.w.applySchedule(f.w.queueSettings())
	}
	if got := failInits(f.w, loadFailure(errDestinationDenied), a, b); got != initOutcomeFailed {
		t.Fatalf("outcome = %v", got)
	}
	for _, d := range []Download{a, b} {
		got, _ := f.store.Get(context.Background(), 1, d.ID)
		if got.Status != StatusFailed || got.Error != errDestinationDenied.Error() {
			t.Fatalf("#%d = %q %q", d.ID, got.Status, got.Error)
		}
	}
	waitFor(t, "the notification", func() bool { return posts.Load() == 1 })
	time.Sleep(50 * time.Millisecond)
	if n := posts.Load(); n != 1 {
		t.Fatalf("%d notifications for one torrent", n)
	}
}

// With one slot, a waiting torrent of the highest priority neither keeps it nor
// takes it back.
func TestInitRetry_WaitingHoldsNoSlot(t *testing.T) {
	f := newRaceFixture(t)
	useFakeClock(f.w)
	ctx := context.Background()
	d := f.add(t, 1, 0)
	if err := f.store.SetPriority(ctx, 1, d.ID, PriorityHigh); err != nil {
		t.Fatal(err)
	}
	d.Priority = PriorityHigh
	live, err := f.store.Create(ctx, Download{UserID: 1, InfoHash: testHashHex, Magnet: "m", Name: "Live", Priority: PriorityLow})
	if err != nil {
		t.Fatal(err)
	}
	one := QueueSettings{MaxActive: 1}
	f.w.applySchedule(one)
	wantStatus(t, f.store, *live, StatusQueued)

	failInits(f.w, dead, d)
	for range 2 {
		f.w.applySchedule(one)
		wantStatus(t, f.store, *live, StatusDownloading)
		wantStatus(t, f.store, d, StatusQueued)
	}
}

func TestInitRetry_UserActionsResetTheWait(t *testing.T) {
	ctx := context.Background()
	pause := func(f *raceFixture, id int) error { return f.store.SetStatus(ctx, 1, id, StatusPaused) }
	for name, c := range map[string]struct {
		act    func(f *raceFixture, id int) error
		resets bool
	}{
		"resume":       {func(f *raceFixture, id int) error { return f.store.Requeue(ctx, 1, id) }, true},
		"batch resume": {func(f *raceFixture, id int) error { _, err := f.store.RequeueByIDs(ctx, 1, []int{id}); return err }, true},
		"resume all":   {func(f *raceFixture, _ int) error { _, err := f.store.RequeueForUser(ctx, 1); return err }, true},
		"priority":     {func(f *raceFixture, id int) error { return f.store.SetPriority(ctx, 1, id, PriorityHigh) }, true},
		"pause and resume": {func(f *raceFixture, id int) error {
			if err := pause(f, id); err != nil {
				return err
			}
			f.w.applySchedule(f.w.queueSettings())
			return f.store.SetStatus(ctx, 1, id, StatusQueued) // keeps queued_since
		}, true},
		"nothing": {func(*raceFixture, int) error { return nil }, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRaceFixture(t)
			useFakeClock(f.w)
			d := f.add(t, 1, 0)
			failInits(f.w, dead, d)
			f.w.applySchedule(f.w.queueSettings())
			if err := c.act(f, d.ID); err != nil {
				t.Fatal(err)
			}
			f.w.applySchedule(f.w.queueSettings())
			want, failures := StatusDownloading, 0
			if !c.resets {
				want, failures = StatusQueued, 1
			}
			wantStatus(t, f.store, d, want)
			if got := failuresOf(f.w, d.ID); got != failures {
				t.Fatalf("failures = %d, want %d", got, failures)
			}
		})
	}
}

// The disk pause (or the user) got there first: not an init failure.
func TestInitRetry_PausedRowStaysPaused(t *testing.T) {
	f := newRaceFixture(t)
	d := f.add(t, 1, 0)
	reason := diskFullPrefix + "no space left"
	if ids, err := f.store.PauseDownloading(context.Background(), []int{d.ID}, reason); err != nil || len(ids) != 1 {
		t.Fatalf("pause = %v, %v", ids, err)
	}
	if got := failInits(f.w, dead, d); got != initOutcomeNone {
		t.Fatalf("outcome = %v", got)
	}
	got, _ := f.store.Get(context.Background(), 1, d.ID)
	if !got.PausedByDisk() || got.Error != reason || failuresOf(f.w, d.ID) != 0 {
		t.Fatalf("row = %q %q, failures %d", got.Status, got.Error, failuresOf(f.w, d.ID))
	}
}

// Stopping the worker cancels its inits; the rows must resume at the next boot.
func TestInitRetry_WorkerStopIsNoFailure(t *testing.T) {
	f := newRaceFixture(t)
	d := f.add(t, 1, 0)
	ctx, cancel := context.WithCancel(context.Background())
	ctx = withInitGen(ctx, f.w.registerGroupPending(Group{Members: []Download{d}}, cancel))
	cancel()
	f.w.failOrRetry(ctx, d, dead)
	wantStatus(t, f.store, d, StatusDownloading)
	if failuresOf(f.w, d.ID) != 0 {
		t.Fatal("counted as a failure")
	}
}

// A file added to a waiting torrent takes the waiting files along: they share
// the init. So does one already downloading.
func TestInitRetry_NewFileTakesTheTorrentAlong(t *testing.T) {
	for _, status := range []string{StatusQueued, StatusDownloading} {
		t.Run(status, func(t *testing.T) {
			f := newRaceFixture(t)
			useFakeClock(f.w)
			a := f.add(t, 1, 0)
			failInits(f.w, dead, a)
			b := f.add(t, 1, 1)
			if err := f.store.SetStatus(context.Background(), 1, b.ID, status); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				f.w.tick()
				f.w.doneWG.Wait()
			}
			if !f.tracked(a.ID) || !f.tracked(b.ID) {
				t.Fatalf("tracked: waiting file %v, new file %v", f.tracked(a.ID), f.tracked(b.ID))
			}
			if failuresOf(f.w, a.ID) != 0 {
				t.Fatal("a success must forget the failures")
			}
		})
	}
}

// Per-file rows beside a whole-torrent row have no init of their own: they wait
// with it instead of keeping the slot.
func TestInitRetry_WholeTorrentTakesItsFileRowsAlong(t *testing.T) {
	f := newRaceFixture(t)
	clock := useFakeClock(f.w)
	whole, rider, other := f.add(t, 1, FileIndexWholeTorrent), f.add(t, 1, 0), f.add(t, 2, 0)
	failInits(f.w, dead, whole)
	f.w.applySchedule(f.w.queueSettings())
	wantStatus(t, f.store, whole, StatusQueued)
	wantStatus(t, f.store, rider, StatusQueued)
	wantStatus(t, f.store, other, StatusDownloading)
	clock.advance(5 * time.Second)
	f.w.applySchedule(f.w.queueSettings())
	wantStatus(t, f.store, whole, StatusDownloading)
	wantStatus(t, f.store, rider, StatusDownloading)
}

// Without the database the row cannot leave its slot, but it still waits.
func TestInitRetry_FailedWriteStillWaits(t *testing.T) {
	f := newRaceFixture(t)
	useFakeClock(f.w)
	d := f.add(t, 1, FileIndexWholeTorrent)
	db, err := sql.Open("pgx", "postgres://unused")
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	live := f.w.store
	f.w.store = &Store{db: dbutil.Wrap(db)}
	outcome := failInits(f.w, dead, d)
	f.w.store = live
	if outcome != initOutcomeRetry {
		t.Fatalf("outcome = %v", outcome)
	}
	f.reconcile(d)
	f.wantLoaded(t, false)
}

// End to end over a real swarm: nobody has the torrent at first, then a peer
// shows up and the next try finishes the download.
func TestInitRetry_FinishesOnceAPeerShowsUp(t *testing.T) {
	src, dir := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(src, "Movie.mkv"))
	seed := torrenttest.NewSeeder(t, src, filepath.Join(src, "Movie.mkv"))
	s, err := streamer.NewLoopbackForTesting(dir, torrenttest.NewFailingStorage(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Client().Close() })
	store := dlwNewStore(t)
	w := NewWorker(WorkerConfig{Store: store, Streamer: s, DataDir: dir, Interval: 20 * time.Millisecond, Tracker: transfer.New()})
	clock := useFakeClock(w)
	d, err := store.Create(context.Background(), Download{UserID: 1, InfoHash: seed.Hash.HexString(), FileIndex: FileIndexWholeTorrent, Magnet: seed.Magnet, Name: "Movie.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	w.Start()
	t.Cleanup(w.Stop)

	waitForStatus(t, store, 1, d.ID, StatusDownloading, 5*time.Second)
	waitForStatus(t, store, 1, d.ID, StatusQueued, 15*time.Second) // no metadata
	if n := len(s.Client().Torrents()); n != 0 {
		t.Fatalf("%d torrents still announce while waiting", n)
	}
	seed.Feed(t, s.Client())
	clock.advance(5 * time.Second)
	waitForStatus(t, store, 1, d.ID, StatusCompleted, 15*time.Second)
}

// Between the failure and the committed requeue, a tick must find the wait and
// neither the init nor a change it could take for the user's.
func TestInitRetry_WaitHoldsBeforeTheRequeueCommits(t *testing.T) {
	f := newRaceFixture(t)
	useFakeClock(f.w)
	d := f.add(t, 1, 0)
	gen := f.w.registerGroupPending(Group{Members: []Download{d}}, func() {})
	f.w.countInitFailure(withInitGen(context.Background(), gen), []Download{d}, true)
	f.w.mu.Lock()
	_, pending := f.w.pending[d.ID]
	f.w.mu.Unlock()
	if pending {
		t.Fatal("the failed init is still pending")
	}
	since := time.Now()
	d.Status, d.QueuedSince = StatusQueued, &since
	if due := f.w.dueRows([]Download{d}); len(due) != 0 {
		t.Fatal("scheduled while waiting")
	}
}

// Resuming a file beside a waiting whole-torrent row starts that row, the one
// that owns the init.
func TestInitRetry_ResumedFileRowStartsTheWholeTorrent(t *testing.T) {
	f := newRaceFixture(t)
	useFakeClock(f.w)
	whole, rider := f.add(t, 1, FileIndexWholeTorrent), f.add(t, 1, 0)
	failInits(f.w, dead, whole)
	if err := f.store.Requeue(context.Background(), 1, rider.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		f.w.tick()
		f.w.doneWG.Wait()
	}
	if !f.tracked(whole.ID) {
		t.Fatal("the whole-torrent row did not start")
	}
}

// Timeouts are never given up, so they must not use up the tries of a failure
// that is.
func TestInitRetry_TimeoutsDoNotUseUpTheTries(t *testing.T) {
	r := initRetries{now: func() time.Time { return time.Unix(0, 0) }}
	d := Download{ID: 1}
	for range 10 {
		r.fail(d, true)
	}
	for try := 1; try < maxInitRetries; try++ {
		if !r.fail(d, false) {
			t.Fatalf("gave up at permanent failure %d of %d", try, maxInitRetries)
		}
	}
	if r.fail(d, false) {
		t.Fatal("still trying after the last permanent failure")
	}
}
