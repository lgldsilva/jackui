package publicationbatch

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// gate is a RunFunc that reports one step, then waits to be released.
type gate struct {
	release chan struct{}
	started chan struct{}
	once    sync.Once
}

func newGate() *gate { return &gate{release: make(chan struct{}), started: make(chan struct{})} }

func (g *gate) run(ctx context.Context, report func(Progress)) (Progress, string) {
	report(Progress{Total: 2, Done: 1, Created: 1})
	g.once.Do(func() { close(g.started) })
	select {
	case <-g.release:
		return Progress{Total: 2, Done: 2, Created: 2}, ""
	case <-ctx.Done():
		return Progress{Total: 2, Done: 1, Created: 1}, "stopped: " + ctx.Err().Error()
	}
}

// A job runs in the background on the runner's context, reports progress,
// and its outcome stays readable by its owner only.
func TestRunnerRunsAndReportsAJob(t *testing.T) {
	r := New(context.Background(), Config{})
	g := newGate()
	snap, err := r.Start(5, "k", g.run)
	if err != nil || snap.Status != Running || snap.ID == "" {
		t.Fatalf("Start = %+v, %v", snap, err)
	}
	<-g.started
	if got, ok := r.Get(5, snap.ID); !ok || got.Progress.Done != 1 || got.Status != Running {
		t.Fatalf("running job %+v %v", got, ok)
	}
	// The same request again is the same job.
	if again, err := r.Start(5, "k", newGate().run); err != nil || again.ID != snap.ID {
		t.Fatalf("second start %+v %v, want the running job", again, err)
	}
	if _, ok := r.Get(6, snap.ID); ok {
		t.Fatal("another owner read the job")
	}
	close(g.release)
	r.Wait()
	got, ok := r.Get(5, snap.ID)
	if !ok || got.Status != Finished || got.Progress.Created != 2 || got.FinishedAt == nil || got.Error != "" {
		t.Fatalf("finished job %+v %v", got, ok)
	}
}

// A job stopped by the server's shutdown is reported as aborted, with why.
func TestRunnerAbortsOnShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := New(ctx, Config{})
	g := newGate()
	snap, err := r.Start(5, "k", g.run)
	if err != nil {
		t.Fatal(err)
	}
	<-g.started
	cancel()
	r.Wait()
	got, _ := r.Get(5, snap.ID)
	if got.Status != Aborted || got.Error == "" || got.Progress.Done != 1 {
		t.Fatalf("aborted job %+v", got)
	}
}

// A panicking job is aborted, not left running forever, and keeps the
// progress it last reported.
func TestRunnerSurvivesAPanickingJob(t *testing.T) {
	r := New(context.Background(), Config{})
	snap, err := r.Start(5, "k", func(_ context.Context, report func(Progress)) (Progress, string) {
		report(Progress{Total: 10, Done: 4, Created: 4})
		panic("boom")
	})
	if err != nil {
		t.Fatal(err)
	}
	r.Wait()
	if got, _ := r.Get(5, snap.ID); got.Status != Aborted || got.Progress.Done != 4 || got.Progress.Total != 10 {
		t.Fatalf("panicked job %+v", got)
	}
}

func TestRunnerLimitsAndPrunes(t *testing.T) {
	r := New(context.Background(), Config{MaxPerOwner: 1, MaxRunning: 2, Keep: time.Minute})
	now := time.Now()
	r.now = func() time.Time { return now }
	a, b := newGate(), newGate()
	ja, err := r.Start(5, "a", a.run)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Start(5, "b", newGate().run); !errors.Is(err, ErrBusy) {
		t.Fatalf("second job of one owner: %v", err)
	}
	if _, err := r.Start(6, "b", b.run); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Start(7, "c", newGate().run); !errors.Is(err, ErrBusy) {
		t.Fatalf("third running job: %v", err)
	}
	close(a.release)
	close(b.release)
	r.Wait()
	if _, ok := r.Get(5, ja.ID); !ok {
		t.Fatal("a finished job is readable")
	}
	now = now.Add(2 * time.Minute)
	if _, ok := r.Get(5, ja.ID); ok {
		t.Fatal("a finished job outlived Keep")
	}
	for name, err := range map[string]error{
		"nil runner": func() error { _, err := (*Runner)(nil).Start(5, "k", a.run); return err }(),
		"owner 0":    func() error { _, err := r.Start(0, "k", a.run); return err }(),
		"nil fn":     func() error { _, err := r.Start(5, "k", nil); return err }(),
	} {
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, ok := (*Runner)(nil).Get(5, "x"); ok {
		t.Fatal("nil runner Get")
	}
}

func TestRunnerTimesAJobOut(t *testing.T) {
	r := New(context.Background(), Config{Timeout: 20 * time.Millisecond})
	snap, err := r.Start(5, "k", newGate().run)
	if err != nil {
		t.Fatal(err)
	}
	r.Wait()
	if got, _ := r.Get(5, snap.ID); got.Status != Aborted {
		t.Fatalf("timed-out job %+v", got)
	}
}
