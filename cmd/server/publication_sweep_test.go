package main

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/publicationdrive"
)

type countingSweeper struct {
	calls atomic.Int64
	res   publicationdrive.SweepResult
	err   error
}

func (s *countingSweeper) Sweep(ctx context.Context) (publicationdrive.SweepResult, error) {
	s.calls.Add(1)
	if _, ok := ctx.Deadline(); !ok {
		return publicationdrive.SweepResult{}, errors.New("sweep without a deadline")
	}
	return s.res, s.err
}

// TestRunOrphanSweepTicksUntilCancelled: the loop sweeps on every tick,
// whatever the sweep reports, and returns once its context ends.
func TestRunOrphanSweepTicksUntilCancelled(t *testing.T) {
	for _, s := range []*countingSweeper{{}, {res: publicationdrive.SweepResult{Trashed: 1, Forgotten: 1}}, {err: errors.New("drive down")}} {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { runOrphanSweep(ctx, s, time.Millisecond); close(done) }()
		deadline := time.After(5 * time.Second)
		for s.calls.Load() < 3 {
			select {
			case <-deadline:
				t.Fatalf("only %d sweeps", s.calls.Load())
			case <-time.After(time.Millisecond):
			}
		}
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("the sweep loop did not stop")
		}
	}
}

// TestPublicationAppStartsAndStopsTheSweeper: start runs the sweeper next to
// the supervisor and close waits for both.
func TestPublicationAppStartsAndStopsTheSweeper(t *testing.T) {
	s := &countingSweeper{}
	a := &publicationApp{sweeper: s, restartWait: time.Hour}
	a.start()
	a.close()
	select {
	case <-a.done:
	default:
		t.Fatal("close returned before the goroutines ended")
	}
}
