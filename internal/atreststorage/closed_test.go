package atreststorage

import (
	"errors"
	"sync"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
)

// Regression (ARM CI panic "assignment to entry in nil map" in handle): the
// engine's hasher goroutine can call MarkComplete, ReadAt or WriteAt after the
// torrent's storage was closed. They must fail with ErrClosed, never panic and
// never reopen a container behind the closed torrent.
func TestPieceCallsAfterCloseFailClosed(t *testing.T) {
	dir := t.TempDir()
	info, plain := testInfo(t)
	cl := newTestClient(t, dir)
	tw := openEngine(t, cl, info, metainfo.Hash{41})
	writePiece(t, tw, info, plain, 0)
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	p := tw.Piece(info.Piece(1))
	if _, err := p.WriteAt(plain[:16], 0); !errors.Is(err, ErrClosed) {
		t.Fatalf("WriteAt after Close = %v, want ErrClosed", err)
	}
	if _, err := p.ReadAt(make([]byte, 16), 0); !errors.Is(err, ErrClosed) {
		t.Fatalf("ReadAt after Close = %v, want ErrClosed", err)
	}
	if err := p.MarkComplete(); !errors.Is(err, ErrClosed) {
		t.Fatalf("MarkComplete after Close = %v, want ErrClosed", err)
	}
}

// A handle fetched just before Close must not reopen its container after it.
func TestHandleRaceWithClose(t *testing.T) {
	dir := t.TempDir()
	info, plain := testInfo(t)
	tw := openEngine(t, newTestClient(t, dir), info, metainfo.Hash{42})
	var wg sync.WaitGroup
	for i := 0; i < info.NumPieces(); i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			p := tw.Piece(info.Piece(i))
			pc := info.Piece(i)
			_, _ = p.WriteAt(plain[pc.Offset():pc.Offset()+pc.Length()], 0)
			_ = p.MarkComplete()
			_, _ = p.ReadAt(make([]byte, 16), 0)
		}(i)
	}
	_ = tw.Close()
	wg.Wait()
}

// A handle closed under a caller refuses every reopen path.
func TestClosedHandleRefusesReopen(t *testing.T) {
	h := newHandle(t, 1)
	if _, err := h.writeAt(unitData(1), 0); err != nil {
		t.Fatal(err)
	}
	if err := h.close(); err != nil {
		t.Fatal(err)
	}
	if err := h.sealRange(0, handleUnit); !errors.Is(err, ErrClosed) {
		t.Fatalf("sealRange = %v", err)
	}
	if err := h.ensureContainer(); !errors.Is(err, ErrClosed) {
		t.Fatalf("ensureContainer = %v", err)
	}
	if _, err := h.readAt(make([]byte, 4), 0); !errors.Is(err, ErrClosed) {
		t.Fatalf("readAt = %v", err)
	}
	tor := &torrent{}
	if err := tor.ensureEmptyFiles(); err != nil {
		t.Fatal(err)
	}
	tor.sizes = []int64{0}
	if err := tor.ensureEmptyFiles(); !errors.Is(err, ErrClosed) {
		t.Fatalf("ensureEmptyFiles on a closed torrent = %v", err)
	}
}
