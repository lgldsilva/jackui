package transfer

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func TestTracker_ListFiltersByUser(t *testing.T) {
	tr := New(2)
	tr.StartFor(1, "a", "local-move", 1, 10)
	tr.StartFor(2, "b", "local-move", 1, 10)
	tr.StartFor(0, "sys", "promote", 1, 10) // system job visible to all

	if n := len(tr.List(1, false)); n != 2 { // own + system
		t.Fatalf("user1 list = %d, want 2", n)
	}
	if n := len(tr.List(2, false)); n != 2 {
		t.Fatalf("user2 list = %d, want 2", n)
	}
	if n := len(tr.List(1, true)); n != 3 {
		t.Fatalf("admin list = %d, want 3", n)
	}
	var otherID string
	for _, s := range tr.List(2, false) {
		if s.UserID == 2 {
			otherID = s.ID
			break
		}
	}
	if otherID == "" {
		t.Fatal("missing user2 job")
	}
	if tr.Cancel(otherID, 1, false) {
		t.Fatal("user1 must not cancel user2 job")
	}
	if !tr.Cancel(otherID, 2, false) {
		t.Fatal("owner should cancel own job")
	}
}

func TestJobLifecycleAndProgress(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	tr := &Tracker{now: clk.Now}

	j := tr.Start("move X", "local-move", 2, 1000)
	if s := j.Snapshot(); s.Status != StatusRunning || s.FilesTotal != 2 || s.BytesTotal != 1000 {
		t.Fatalf("initial: %+v", s)
	}

	j.AddBytes(500)
	clk.advance(time.Second)
	j.AddBytes(500)
	j.FileDone()
	j.FileDone()

	s := j.Snapshot()
	if s.BytesDone != 1000 || s.FilesDone != 2 {
		t.Fatalf("bytes/files: %+v", s)
	}
	if s.Progress != 1.0 {
		t.Fatalf("progress = %v, want 1.0", s.Progress)
	}
	if s.RatePerSec <= 0 {
		t.Fatalf("rate = %d, want > 0 (window active)", s.RatePerSec)
	}

	j.Done()
	if got := j.Snapshot().Status; got != StatusDone {
		t.Fatalf("status = %q, want done", got)
	}
	if got := j.Snapshot().RatePerSec; got != 0 {
		t.Fatalf("rate after done = %d, want 0", got)
	}

	if n := len(tr.List(0, true)); n != 1 {
		t.Fatalf("List = %d jobs, want 1", n)
	}
	// Past the retention window, the finished job disappears.
	clk.advance(doneRetentionTTL + time.Second)
	if n := len(tr.List(0, true)); n != 0 {
		t.Fatalf("List after retention = %d, want 0", n)
	}
}

func TestJobFail(t *testing.T) {
	tr := New()
	j := tr.Start("x", "promote", 1, 0)
	j.Fail(errors.New("boom"))
	s := j.Snapshot()
	if s.Status != StatusFailed || s.Error != "boom" {
		t.Fatalf("fail: %+v", s)
	}
}

func TestProgressReader(t *testing.T) {
	var got int64
	r := ProgressReader(strings.NewReader("hello world"), func(n int64) { got += n })
	if _, err := io.Copy(io.Discard, r); err != nil {
		t.Fatal(err)
	}
	if got != 11 {
		t.Fatalf("reported %d bytes, want 11", got)
	}
	// nil callback → passes the raw reader through, no panic.
	if _, err := io.Copy(io.Discard, ProgressReader(strings.NewReader("hi"), nil)); err != nil {
		t.Fatal(err)
	}
}

func TestNilJobSafe(t *testing.T) {
	var j *Job
	j.AddBytes(10)
	j.AddSkipped(10)
	j.FileDone()
	j.Done()
	j.AddBytesFunc()(5) // must not panic
}

// AddSkipped advances progress (bytes already present at the destination,
// resume) WITHOUT entering the rate window — otherwise skipping a large file
// would spike an absurd rate. We verify: bytesDone goes up, RatePerSec stays 0.
func TestAddSkippedAdvancesProgressNotRate(t *testing.T) {
	tr := New()
	j := tr.Start("resume", "promote", 2, 1000)
	j.AddSkipped(600)
	s := j.Snapshot()
	if s.BytesDone != 600 {
		t.Fatalf("BytesDone = %d, want 600", s.BytesDone)
	}
	if s.RatePerSec != 0 {
		t.Fatalf("RatePerSec = %d, want 0 (skip does not count toward the rate)", s.RatePerSec)
	}
	j.AddSkipped(-1) // guard: ignored
	if j.Snapshot().BytesDone != 600 {
		t.Fatal("AddSkipped(<=0) should be a no-op")
	}
}

func TestSetBytesTotalLateAndGuards(t *testing.T) {
	tr := New()
	j := tr.Start("late", "promote", 0, 0) // totals unknown at start
	j.SetBytesTotal(-5)                    // negative is ignored (guard)
	j.SetBytesTotal(200)
	j.AddBytes(100)
	if s := j.Snapshot(); s.BytesTotal != 200 || s.Progress != 0.5 {
		t.Fatalf("late totals: %+v", s)
	}
	var nilJob *Job
	nilJob.SetBytesTotal(10) // no-op, must not panic
}

func TestAddBytesFuncOnLiveJob(t *testing.T) {
	tr := New()
	j := tr.Start("x", "local-move", 1, 100)
	j.AddBytesFunc()(40) // non-nil path delegates to AddBytes
	if s := j.Snapshot(); s.BytesDone != 40 {
		t.Fatalf("AddBytesFunc didn't apply: %+v", s)
	}
}

func TestRateWindowPrunesStaleSamples(t *testing.T) {
	clk := &fakeClock{t: time.Unix(2000, 0)}
	tr := &Tracker{now: clk.Now}
	j := tr.Start("move", "local-move", 0, 10000)
	j.AddBytes(1000)
	clk.advance(rateWindow + time.Second) // first sample falls out of the window
	j.AddBytes(2000)                      // pruneLocked trims the stale sample (i>0)
	s := j.Snapshot()
	if s.BytesDone != 3000 {
		t.Fatalf("bytesDone=%d, want 3000", s.BytesDone)
	}
}

func TestProgressByFilesWhenNoBytesTotal(t *testing.T) {
	tr := New()
	j := tr.Start("dir move", "local-move", 4, 0) // bytesTotal unknown
	j.FileDone()
	j.FileDone()
	if p := j.Snapshot().Progress; p != 0.5 {
		t.Fatalf("progress by files = %v, want 0.5", p)
	}
}

// Submit bounds concurrency: with cap 1, the first job runs and the rest queue;
// releasing the running one lets the queue drain.
func TestSubmitBoundsConcurrencyAndQueues(t *testing.T) {
	tr := New(1)
	release := make(chan struct{})
	started := make(chan struct{}, 3)
	for i := 0; i < 3; i++ {
		tr.Submit("j", "local-move", 1, 0, func(j *Job) {
			started <- struct{}{}
			<-release
			j.Done()
		})
	}
	<-started // one job acquired the single slot and is running

	running, queued := 0, 0
	for _, s := range tr.List(0, true) {
		switch s.Status {
		case StatusRunning:
			running++
		case StatusQueued:
			queued++
		}
	}
	if running != 1 || queued != 2 {
		t.Fatalf("running=%d queued=%d, want 1/2 (cap=1)", running, queued)
	}

	close(release) // drain
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if !tr.WaitIdle(ctx) {
		t.Fatal("not all 3 jobs finished after releasing the queue")
	}
	done := 0
	for _, s := range tr.List(0, true) {
		if s.Status == StatusDone {
			done++
		}
	}
	if done != 3 {
		t.Fatalf("done=%d after releasing the queue, want 3", done)
	}
}

// Submit on a nil Tracker still runs fn (with a nil Job) — tracking disabled.
func TestSubmitNilTrackerRunsFn(t *testing.T) {
	var tr *Tracker
	done := make(chan struct{})
	tr.Submit("x", "local-move", 1, 0, func(j *Job) {
		if j != nil {
			t.Errorf("expected nil Job on nil tracker")
		}
		close(done)
	})
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("fn did not run on nil tracker")
	}
}

// ActiveCount counts only Queued/Running jobs; WaitIdle drains them or times out.
func TestActiveCountAndWaitIdle(t *testing.T) {
	tr := New(2)

	if n := tr.ActiveCount(); n != 0 {
		t.Fatalf("ActiveCount on empty tracker = %d, want 0", n)
	}

	release := make(chan struct{})
	var started sync.WaitGroup
	started.Add(2)
	for i := 0; i < 2; i++ {
		tr.Submit("move", "local-move", 1, 100, func(j *Job) {
			started.Done()
			<-release
			j.Done()
		})
	}
	started.Wait()

	if n := tr.ActiveCount(); n != 2 {
		t.Fatalf("ActiveCount with 2 running = %d, want 2", n)
	}

	// WaitIdle should time out while the jobs are still active.
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	if tr.WaitIdle(ctx) {
		t.Error("WaitIdle returned true with jobs still active")
	}
	cancel()

	// Release the jobs → WaitIdle should drain within the timeout.
	close(release)
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	if !tr.WaitIdle(ctx2) {
		t.Errorf("WaitIdle did not drain after finishing the jobs (active=%d)", tr.ActiveCount())
	}
}

// WaitIdle/ActiveCount on a nil *Tracker are safe no-ops (tracking disabled).
func TestWaitIdleNilTracker(t *testing.T) {
	var tr *Tracker
	if tr.ActiveCount() != 0 {
		t.Error("ActiveCount nil != 0")
	}
	if !tr.WaitIdle(context.Background()) {
		t.Error("WaitIdle on nil should return true")
	}
}

func TestOnChangeFiresForOwnedJobs(t *testing.T) {
	tr := New()
	var got []int
	tr.SetOnChange(func(id int) { got = append(got, id) })
	first := tr.StartFor(7, "a", "move", 1, 1)
	first.Done()
	second := tr.StartFor(9, "b", "move", 1, 1)
	if !tr.Cancel(second.ID(), 9, false) {
		t.Fatal("cancel failed")
	}
	want := []int{7, 7, 9, 9}
	if !slices.Equal(got, want) {
		t.Fatalf("notifications: %v, want %v", got, want)
	}
	var nilTracker *Tracker
	nilTracker.SetOnChange(func(int) { t.Fatal("nil tracker called callback") })
}
