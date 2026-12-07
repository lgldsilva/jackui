package publicationstream

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// countingPiece records every mutation that reaches the real storage.
type countingPiece struct {
	storage.PieceImpl
	writes, marks *atomic.Int64
	unmarks       *atomic.Int64
	// block, when set, holds every WriteAt until it is closed.
	block   chan struct{}
	entered chan struct{}
}

func (p countingPiece) WriteAt(b []byte, _ int64) (int, error) {
	if p.block != nil {
		p.entered <- struct{}{}
		<-p.block
	}
	p.writes.Add(1)
	return len(b), nil
}
func (p countingPiece) MarkComplete() error    { p.marks.Add(1); return nil }
func (p countingPiece) MarkNotComplete() error { p.unmarks.Add(1); return nil }

// After Close, a chunk write or a promotion the torrent library still
// issues (its connection goroutines may outlive Client.Close) must not reach
// the cache: Close hands the disk reservation back and the cache directory
// may be removed. It is refused without being recorded as a storage fault.
func TestNoStorageMutationReachesTheCacheAfterClose(t *testing.T) {
	var writes, marks, unmarks atomic.Int64
	fctx, fcancel := newFaultState()
	_, cancel := context.WithCancel(context.Background())
	s := &Source{logger: slog.New(slog.DiscardHandler), faultCtx: fctx, faultCancel: fcancel, cancel: cancel}
	tor, err := faultStorage{ClientImpl: stubStorage{countingPiece{writes: &writes, marks: &marks, unmarks: &unmarks}}, src: s}.OpenTorrent(context.Background(), nil, metainfo.Hash{})
	if err != nil {
		t.Fatal(err)
	}
	piece := tor.Piece(metainfo.Piece{})
	if _, err := piece.WriteAt([]byte("x"), 0); err != nil || writes.Load() != 1 {
		t.Fatalf("write before Close: err=%v writes=%d, want it to reach the storage", err, writes.Load())
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if n, err := piece.WriteAt([]byte("y"), 0); err == nil || n != 0 {
		t.Fatalf("write after Close: n=%d err=%v, want a refusal", n, err)
	}
	if err := piece.MarkComplete(); err == nil {
		t.Fatal("promotion after Close was accepted")
	}
	if err := piece.MarkNotComplete(); err == nil {
		t.Fatal("un-marking after Close was accepted")
	}
	if writes.Load() != 1 || marks.Load() != 0 || unmarks.Load() != 0 {
		t.Fatalf("storage saw writes=%d marks=%d unmarks=%d after Close, want 1, 0 and 0", writes.Load(), marks.Load(), unmarks.Load())
	}
	if ferr := s.storageFault(); ferr != nil {
		t.Fatalf("a refusal after Close was recorded as a storage fault: %v", ferr)
	}
}

// Close waits for a mutation already in flight: the disk reservation is
// handed back only after that write returned.
func TestCloseWaitsForAStorageWriteInFlight(t *testing.T) {
	var writes, marks, unmarks atomic.Int64
	block, entered := make(chan struct{}), make(chan struct{})
	fctx, fcancel := newFaultState()
	_, cancel := context.WithCancel(context.Background())
	var released atomic.Bool
	s := &Source{logger: slog.New(slog.DiscardHandler), faultCtx: fctx, faultCancel: fcancel, cancel: cancel}
	s.releaseHook = func() { released.Store(true) }
	tor, err := faultStorage{ClientImpl: stubStorage{countingPiece{writes: &writes, marks: &marks, unmarks: &unmarks, block: block, entered: entered}}, src: s}.OpenTorrent(context.Background(), nil, metainfo.Hash{})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = tor.Piece(metainfo.Piece{}).WriteAt([]byte("x"), 0) }()
	<-entered
	closed := make(chan struct{})
	go func() { _ = s.Close(); close(closed) }()
	select {
	case <-closed:
		t.Fatal("Close returned while a storage write was still in flight")
	case <-time.After(100 * time.Millisecond):
	}
	close(block)
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return after the write finished")
	}
	if writes.Load() != 1 {
		t.Fatalf("writes=%d, want the in-flight write to complete", writes.Load())
	}
}
