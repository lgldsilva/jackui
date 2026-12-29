package torrenttotals

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/lgldsilva/jackui/internal/streamer"
)

type committingStore struct {
	*fakeStore
	committed, acknowledged chan struct{}
}

func (s *committingStore) Add(_ context.Context, deltas []Delta) error {
	s.stored = map[string]Totals{hashA: {Uploaded: 1000 + deltas[0].Uploaded, CountedSince: s.now()}}
	close(s.committed)
	<-s.acknowledged
	return nil
}

func TestTotalsDuringCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBench()
		s := &committingStore{b.store, make(chan struct{}), make(chan struct{})}
		b.r.store = s
		b.loaded[hashA] = Loaded{Handle: &fakeHandle{streamer.TransferCounters{Uploaded: 100}}}
		b.step(0)
		go b.flush(true)
		<-s.committed
		read := func() {
			got, err := b.r.Totals(t.Context(), map[Asked]Live{mine(hashA): {}})
			if err != nil || got[mine(hashA)].Uploaded != 1100 {
				t.Errorf("uploaded = %d, want 1100 (%v)", got[mine(hashA)].Uploaded, err)
			}
		}
		go read()
		synctest.Wait()
		close(s.acknowledged)
		synctest.Wait()
		read()
	})
}

type delayedReadStore struct {
	*fakeStore
	snapshot, resume chan struct{}
}

func (s *delayedReadStore) Get(ctx context.Context, asked []Asked) (map[Asked]Stored, error) {
	out, err := s.fakeStore.Get(ctx, asked)
	if s.snapshot != nil {
		close(s.snapshot)
		<-s.resume
		s.snapshot = nil
	}
	return out, err
}

func TestTotalsRecheckAfterFlush(t *testing.T) {
	b := newBench()
	s := &delayedReadStore{b.store, make(chan struct{}), make(chan struct{})}
	b.r.store = s
	b.loaded[hashA] = Loaded{Handle: &fakeHandle{streamer.TransferCounters{Uploaded: 100}}}
	b.step(0)
	done := make(chan struct{})
	go func() {
		defer close(done)
		got, err := b.r.Totals(t.Context(), map[Asked]Live{mine(hashA): {}})
		if err != nil || got[mine(hashA)].Uploaded != 100 {
			t.Errorf("lost the flush: %v, %v", got, err)
		}
	}()
	<-s.snapshot
	b.flush(true)
	s.stored = map[string]Totals{hashA: {Uploaded: 100, CountedSince: b.clock}}
	close(s.resume)
	<-done
}

func TestTotalsCancelledDuringCommit(t *testing.T) {
	b := newBench()
	s := &committingStore{b.store, make(chan struct{}), make(chan struct{})}
	b.r.store = s
	b.loaded[hashA] = Loaded{Handle: &fakeHandle{streamer.TransferCounters{Uploaded: 100}}}
	b.step(0)
	done := make(chan struct{})
	go func() { defer close(done); b.flush(true) }()
	<-s.committed
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := b.r.Totals(ctx, map[Asked]Live{mine(hashA): {}})
	close(s.acknowledged)
	<-done
	if err != context.Canceled {
		t.Errorf("canceled reader: %v", err)
	}
}
