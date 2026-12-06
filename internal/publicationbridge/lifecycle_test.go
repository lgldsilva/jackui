package publicationbridge

import (
	"context"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/diskbudget"
	"github.com/lgldsilva/jackui/internal/publicationpiecesstream"
	"github.com/lgldsilva/jackui/internal/publicationsource"
)

// parkOpens makes every open stop right after taking the slot until the
// returned release is called; entered receives once per parked open.
func parkOpens(s *Stager) (entered chan struct{}, release func()) {
	entered, gate := make(chan struct{}, 4), make(chan struct{})
	s.beforeOpen = func() { entered <- struct{}{}; <-gate }
	return entered, func() { close(gate) }
}

func asyncOpen(ctx context.Context, s *Stager) chan error {
	done := make(chan error, 1)
	go func() {
		body, err := open(ctx, s, ref)
		if body != nil {
			_ = body.Close()
		}
		done <- err
	}()
	return done
}

func waitErr(t *testing.T, done chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("open did not return within 5s")
		return nil
	}
}

func (s *Stager) slots() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.open)
}

// Close while a Source is being opened: the open ends with ErrClosed and
// leaves no Source, directory or slot behind.
func TestCloseWhileASourceIsOpeningReleasesIt(t *testing.T) {
	fx := buildFixture(t, 10)
	s := fx.stager(t, nil)
	entered, release := parkOpens(s)
	done := asyncOpen(withTimeout(t), s)
	<-entered
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	release()
	if err := waitErr(t, done); !errors.Is(err, ErrClosed) {
		t.Fatalf("err=%v, want ErrClosed", err)
	}
	if left := entries(t, fx.cacheRoot); len(left) != 0 || s.slots() != 0 {
		t.Fatalf("left %v and %d slot(s)", left, s.slots())
	}
}

// Two opens of one torrent at the same time: the second is busy at once,
// without waiting for the first.
func TestConcurrentOpensOfOneTorrentAreBusy(t *testing.T) {
	fx := buildFixture(t, 11)
	s := fx.stager(t, nil)
	entered, release := parkOpens(s)
	first := asyncOpen(withTimeout(t), s)
	<-entered
	if _, err := open(withTimeout(t), s, ref); !errors.Is(err, publicationsource.ErrBusy) {
		t.Fatalf("second open err=%v, want ErrBusy", err)
	}
	release()
	if err := waitErr(t, first); err != nil {
		t.Fatalf("first open: %v", err)
	}
}

// A body refused after the Source opened (its memory does not fit) gives
// back the Source, the disk reservation, the directory and the slot.
func TestARefusedBodyReleasesItsSource(t *testing.T) {
	fx := buildFixture(t, 12)
	coord, err := diskbudget.New(diskbudget.Config{Domain: "bridge-mem",
		Probe: func(context.Context) (int64, error) { return 1 << 40, nil }})
	if err != nil {
		t.Fatal(err)
	}
	s := fx.stager(t, func(c *Config) { c.DiskBudget, c.Memory = coord, publicationpiecesstream.NewMemoryBudget(-1) })
	for i := 0; i < 2; i++ { // the second open proves the slot was freed
		if _, err := open(withTimeout(t), s, ref); !errors.Is(err, publicationsource.ErrBudget) {
			t.Fatalf("open %d err=%v, want ErrBudget", i, err)
		}
	}
	if left := entries(t, fx.cacheRoot); len(left) != 0 || s.slots() != 0 || coord.InFlight() != 0 {
		t.Fatalf("left %v, %d slot(s), %d bytes reserved", left, s.slots(), coord.InFlight())
	}
}

// An attempt that ends while its open waits on the disk coordinator ends
// the open, and frees the slot for the next attempt.
func TestAnAttemptEndsAnOpenWaitingOnTheDiskCoordinator(t *testing.T) {
	fx := buildFixture(t, 13)
	var probes atomic.Int64
	coord, err := diskbudget.New(diskbudget.Config{Domain: "bridge-slow", Probe: func(ctx context.Context) (int64, error) {
		if probes.Add(1) == 1 {
			<-ctx.Done()
			return 0, ctx.Err()
		}
		return 1 << 40, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	s := fx.stager(t, func(c *Config) { c.DiskBudget = coord })
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := open(ctx, s, ref); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v, want the attempt's deadline", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("the open outlived its attempt by %v", took)
	}
	if s.slots() != 0 || coord.InFlight() != 0 {
		t.Fatalf("%d slot(s), %d bytes reserved after the cancelled open", s.slots(), coord.InFlight())
	}
	body, err := open(withTimeout(t), s, ref)
	if err != nil {
		t.Fatalf("the next attempt: %v", err)
	}
	_ = body.Close()
}

// A Read waiting for data that never comes ends when its attempt does.
func TestAnAttemptEndsABlockedRead(t *testing.T) {
	fx := buildFixture(t, 14)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := l.Addr().String()
	l.Close()
	s := fx.stager(t, func(c *Config) { c.Peers, c.StallTimeout = []string{dead}, 30*time.Second })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body, err := open(ctx, s, ref)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	time.AfterFunc(200*time.Millisecond, cancel)
	start := time.Now()
	if _, err := io.ReadAll(body); !errors.Is(err, context.Canceled) {
		t.Fatalf("read err=%v, want the attempt's cancellation", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("the read outlived its attempt by %v", took)
	}
}
