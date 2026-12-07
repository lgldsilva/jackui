package publicationstream

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// pieceFault is what the injected storage does to every piece: refuse chunk
// writes with writeErr, write only half of each chunk (shortWrite), or
// refuse the promotion of a hashed piece with markErr.
type pieceFault struct {
	writeErr   error
	shortWrite bool
	markErr    error
	// With markErr: let the first promoteFirst promotions succeed, and make
	// a failing one leave a TRUNCATED completed piece file behind, the way a
	// real ENOSPC in the promotion copy does (O_TRUNC, then a short copy).
	promoteFirst int64
	truncateIn   string // cache dir; "" = fail without writing anything
	promoted     *atomic.Int64
}

type faultyClient struct {
	storage.ClientImpl
	fault pieceFault
}

func (c faultyClient) OpenTorrent(ctx context.Context, info *metainfo.Info, ih metainfo.Hash) (storage.TorrentImpl, error) {
	t, err := c.ClientImpl.OpenTorrent(ctx, info, ih)
	if err != nil {
		return t, err
	}
	if inner := t.Piece; inner != nil {
		t.Piece = func(p metainfo.Piece) storage.PieceImpl { return faultyPiece{PieceImpl: inner(p), fault: c.fault} }
	}
	if inner := t.PieceWithHash; inner != nil {
		t.PieceWithHash = func(p metainfo.Piece, h g.Option[[]byte]) storage.PieceImpl {
			return faultyPiece{PieceImpl: inner(p, h), fault: c.fault, hash: hex.EncodeToString(h.UnwrapOr(nil))}
		}
	}
	return t, nil
}

type faultyPiece struct {
	storage.PieceImpl
	fault pieceFault
	hash  string
}

func (p faultyPiece) WriteAt(b []byte, off int64) (int, error) {
	if p.fault.writeErr != nil {
		return 0, p.fault.writeErr
	}
	if p.fault.shortWrite {
		return p.PieceImpl.WriteAt(b[:len(b)/2], off)
	}
	return p.PieceImpl.WriteAt(b, off)
}

func (p faultyPiece) MarkComplete() error {
	f := p.fault
	if f.markErr == nil || (f.promoted != nil && f.promoted.Add(1) <= f.promoteFirst) {
		return p.PieceImpl.MarkComplete()
	}
	if f.truncateIn != "" {
		if err := p.PieceImpl.MarkComplete(); err != nil {
			return err
		}
		completed := filepath.Join(f.truncateIn, "completed", p.hash)
		fi, err := os.Stat(completed)
		if err != nil {
			return err
		}
		if err := os.Truncate(completed, fi.Size()/2); err != nil {
			return err
		}
	}
	return f.markErr
}

func diskFull() error { return &os.PathError{Op: "write", Path: "chunk", Err: syscall.ENOSPC} }

func withFault(f pieceFault) func(*Config) {
	return func(c *Config) {
		c.wrapStorage = func(impl storage.ClientImpl) storage.ClientImpl { return faultyClient{impl, f} }
	}
}

// A storage that refuses to write is a terminal, recognizable failure of the
// source: the read ends at once with the storage's own cause, never as a
// stall, and no re-add or client rebuild is spent on it.
func TestStorageWriteFailureEndsTheBodyWithItsCause(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fault pieceFault
		want  error
	}{
		{"chunk write ENOSPC", pieceFault{writeErr: diskFull()}, syscall.ENOSPC},
		{"chunk write EDQUOT", pieceFault{writeErr: &os.PathError{Op: "write", Path: "chunk", Err: syscall.EDQUOT}}, syscall.EDQUOT},
		{"short chunk write", pieceFault{shortWrite: true}, io.ErrShortWrite},
		{"piece promotion ENOSPC", pieceFault{markErr: diskFull()}, syscall.ENOSPC},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, smallSpecs)
			seed := startSeeder(t, h.fx)
			s := h.source(t, seed.addr, withFault(tc.fault))
			st := h.stager(s, 0)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			body, err := st.OpenBody(ctx, st.NodeID, st.SourcePath, st.AssetID, st.AssetVersion)
			if err != nil {
				t.Fatal(err)
			}
			defer body.Close()
			start := time.Now()
			_, err = io.Copy(io.Discard, body)
			if !errors.Is(err, ErrStorage) || !errors.Is(err, tc.want) || errors.Is(err, ErrStalled) {
				t.Fatalf("read err=%v, want ErrStorage wrapping %v and never ErrStalled", err, tc.want)
			}
			if d := time.Since(start); d >= stallIn {
				t.Fatalf("the storage failure took %s to end the read, at least the stall timeout %s", d, stallIn)
			}
			if serr := body.(*Body).SourceError(); !errors.Is(serr, ErrStorage) {
				t.Fatalf("SourceError=%v, want the storage failure recorded", serr)
			}
			if stats := s.Stats(); stats.Stalls != 0 || stats.Rebuilds != 0 {
				t.Fatalf("stats=%+v, want no stall and no rebuild spent on a storage failure", stats)
			}
		})
	}
}

// The failure is the Source's, not one body's: a later body or piece reader
// is refused with the same cause before reading anything.
func TestStorageFailureRefusesLaterReaders(t *testing.T) {
	h := newHarness(t, smallSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, withFault(pieceFault{writeErr: diskFull()}))
	st := h.stager(s, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	body, err := st.OpenBody(ctx, st.NodeID, st.SourcePath, st.AssetID, st.AssetVersion)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, body); !errors.Is(err, ErrStorage) {
		t.Fatalf("first read err=%v, want ErrStorage", err)
	}
	_ = body.Close()
	if _, err := st.OpenBody(ctx, st.NodeID, st.SourcePath, st.AssetID, st.AssetVersion); !errors.Is(err, ErrStorage) || !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("OpenBody after the failure err=%v, want ErrStorage wrapping ENOSPC", err)
	}
	if _, err := s.OpenPieceReader(ctx); !errors.Is(err, ErrStorage) {
		t.Fatalf("OpenPieceReader after the failure err=%v, want ErrStorage", err)
	}
}

// A piece reader waiting for a piece the storage cannot keep ends with the
// storage cause, never as a stall: a refused chunk write leaves the read
// blocked (downloads stop), so the fault itself must wake it.
func TestStorageFailureEndsAPieceRead(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fault pieceFault
	}{
		{"chunk write ENOSPC", pieceFault{writeErr: diskFull()}},
		{"piece promotion ENOSPC", pieceFault{markErr: diskFull()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, smallSpecs)
			seed := startSeeder(t, h.fx)
			s := h.source(t, seed.addr, withFault(tc.fault))
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			pr, err := s.OpenPieceReader(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer pr.Close()
			start := time.Now()
			err = pr.ReadPiece(ctx, 0, make([]byte, pr.PieceLen(0)))
			if !errors.Is(err, ErrPieceUnavailable) || !errors.Is(err, ErrStorage) || !errors.Is(err, syscall.ENOSPC) || errors.Is(err, ErrStalled) {
				t.Fatalf("ReadPiece err=%v, want ErrPieceUnavailable wrapping ErrStorage and ENOSPC, never ErrStalled", err)
			}
			if d := time.Since(start); d >= stallIn {
				t.Fatalf("the storage failure took %s to end the piece read", d)
			}
		})
	}
}

// stubStorage is a storage client that builds its pieces with the plain
// Piece constructor only (resource pieces use PieceWithHash).
type stubStorage struct{ piece storage.PieceImpl }

func (c stubStorage) OpenTorrent(context.Context, *metainfo.Info, metainfo.Hash) (storage.TorrentImpl, error) {
	return storage.TorrentImpl{Piece: func(metainfo.Piece) storage.PieceImpl { return c.piece }}, nil
}

type refusingPiece struct{ storage.PieceImpl }

func (refusingPiece) WriteAt([]byte, int64) (int, error) { return 0, diskFull() }

// Whichever constructor a storage provides, its pieces report to the Source.
func TestFaultStorageWrapsThePlainPieceConstructor(t *testing.T) {
	fctx, fcancel := newFaultState()
	s := &Source{logger: slog.New(slog.DiscardHandler), faultCtx: fctx, faultCancel: fcancel}
	tor, err := faultStorage{ClientImpl: stubStorage{refusingPiece{}}, src: s}.OpenTorrent(context.Background(), nil, metainfo.Hash{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tor.Piece(metainfo.Piece{}).WriteAt([]byte("x"), 0); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("WriteAt err=%v, want the storage's ENOSPC passed through", err)
	}
	if ferr := s.storageFault(); !errors.Is(ferr, ErrStorage) || !errors.Is(ferr, syscall.ENOSPC) {
		t.Fatalf("storageFault=%v, want ErrStorage wrapping ENOSPC", ferr)
	}
}

// A promotion that failed never leaves a piece that a reopened Source
// trusts, and the pieces promoted before it stay: piece 0 promotes, piece 1's
// promotion fails leaving a truncated completed file, and the next Source
// over the same cache keeps piece 0, drops piece 1 and delivers the exact
// content.
func TestReopenAfterAFailedPromotionDeliversTheExactContent(t *testing.T) {
	h := newHarness(t, smallSpecs)
	seed := startSeeder(t, h.fx)
	cacheDir := filepath.Join(h.tmp, "cache")
	fault := pieceFault{markErr: diskFull(), promoteFirst: 1, truncateIn: cacheDir, promoted: new(atomic.Int64)}
	failing := h.source(t, seed.addr, func(c *Config) {
		c.Readahead = pieceLen // one piece at a time: piece 0 promotes before piece 1
		withFault(fault)(c)
	})
	st := h.stager(failing, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	body, err := st.OpenBody(ctx, st.NodeID, st.SourcePath, st.AssetID, st.AssetVersion)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, body); !errors.Is(err, ErrStorage) {
		t.Fatalf("read err=%v, want ErrStorage", err)
	}
	_ = body.Close()
	if err := failing.Close(); err != nil {
		t.Fatal(err)
	}
	if n := fault.promoted.Load(); n < 2 {
		t.Fatalf("%d promotion(s) attempted, want piece 0 promoted and piece 1 failed", n)
	}
	healthy := h.source(t, seed.addr, nil)
	tor, ok := healthy.torrentHandle()
	if !ok {
		t.Fatal("no torrent")
	}
	if !tor.PieceState(0).Complete || tor.PieceState(1).Complete {
		t.Fatalf("reopened piece states 0=%+v 1=%+v, want piece 0 kept and the truncated piece 1 dropped", tor.PieceState(0), tor.PieceState(1))
	}
	st = h.stager(healthy, 0)
	body, err = st.OpenBody(ctx, st.NodeID, st.SourcePath, st.AssetID, st.AssetVersion)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	n, err := io.Copy(io.Discard, body)
	if err != nil || n != st.Size {
		t.Fatalf("reopened read n=%d err=%v, want all %d bytes", n, err, st.Size)
	}
	if err := body.(*Body).Verify(st.Size, st.digest); err != nil {
		t.Fatalf("reopened content does not match the fixture: %v", err)
	}
}

// A body that already exists is ended by the fault even when the bytes it
// asks for are already in the cache: the fault is checked before every
// read, not only through the asynchronous wake.
func TestAStorageFaultEndsABodyServingCachedBytes(t *testing.T) {
	h := newHarness(t, smallSpecs)
	seed := startSeeder(t, h.fx)
	s := h.source(t, seed.addr, nil)
	st := h.stager(s, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	body, err := st.OpenBody(ctx, st.NodeID, st.SourcePath, st.AssetID, st.AssetVersion)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	if _, err := io.ReadFull(body, make([]byte, 1024)); err != nil {
		t.Fatal(err)
	}
	s.recordStorageFault("promoting a hashed piece", diskFull())
	if n, err := body.Read(make([]byte, 1024)); n != 0 || !errors.Is(err, ErrStorage) {
		t.Fatalf("read after the fault n=%d err=%v, want 0 and ErrStorage", n, err)
	}
	if serr := body.(*Body).SourceError(); !errors.Is(serr, ErrStorage) {
		t.Fatalf("SourceError=%v, want the fault", serr)
	}
}

// deadPeer is a loopback address nobody listens on: reads wait for data that
// never comes.
func deadPeer(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

// A fault recorded while a read waits for a piece that is not coming (it may
// come from another piece's write or promotion) wakes that read at once.
func TestAStorageFaultWakesABlockedRead(t *testing.T) {
	for _, tc := range []struct {
		name string
		read func(ctx context.Context, h *harness, s *Source) error
	}{
		{"body", func(ctx context.Context, h *harness, s *Source) error {
			st := h.stager(s, 0)
			body, err := st.OpenBody(ctx, st.NodeID, st.SourcePath, st.AssetID, st.AssetVersion)
			if err != nil {
				return err
			}
			defer body.Close()
			_, err = body.Read(make([]byte, 1024))
			return err
		}},
		{"piece reader", func(ctx context.Context, _ *harness, s *Source) error {
			pr, err := s.OpenPieceReader(ctx)
			if err != nil {
				return err
			}
			defer pr.Close()
			return pr.ReadPiece(ctx, 0, make([]byte, pr.PieceLen(0)))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, smallSpecs)
			s := h.source(t, deadPeer(t), func(c *Config) { c.StallTimeout = 5 * time.Second })
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- tc.read(ctx, h, s) }()
			select {
			case err := <-done:
				t.Fatalf("read ended with %v before any fault", err)
			case <-time.After(300 * time.Millisecond):
			}
			faultAt := time.Now()
			s.recordStorageFault("promoting a hashed piece", diskFull())
			select {
			case err := <-done:
				if !errors.Is(err, ErrStorage) || !errors.Is(err, syscall.ENOSPC) || errors.Is(err, ErrStalled) {
					t.Fatalf("read err=%v, want ErrStorage wrapping ENOSPC, never ErrStalled", err)
				}
				if d := time.Since(faultAt); d > time.Second {
					t.Fatalf("the blocked read took %s to wake after the fault", d)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("the fault did not wake the blocked read")
			}
		})
	}
}

// A fault that lands while a stall is being recovered refuses the client
// rebuild it led to: no new client over a full disk, the reserved budget is
// given back, and the read ends with the storage cause, not as a stall.
func TestAStorageFaultRefusesTheRebuildOfAStall(t *testing.T) {
	h := newHarness(t, standardSpecs)
	poison := startPoisonSeeder(t, h)
	s := h.source(t, poison.addr, func(c *Config) { c.StallTimeout = 300 * time.Millisecond })
	s.recoveryHook = func(stage string) {
		if stage == "stall" {
			s.recordStorageFault("promoting a hashed piece", diskFull())
		}
	}
	s.mu.Lock()
	oldClient := s.client
	s.mu.Unlock()
	st := h.stager(s, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	body, err := st.OpenBody(ctx, st.NodeID, st.SourcePath, st.AssetID, st.AssetVersion)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	_, err = io.Copy(io.Discard, body)
	if !errors.Is(err, ErrStorage) || !errors.Is(err, syscall.ENOSPC) || errors.Is(err, ErrStalled) {
		t.Fatalf("read err=%v, want ErrStorage wrapping ENOSPC, never ErrStalled", err)
	}
	s.mu.Lock()
	installed := s.client
	s.mu.Unlock()
	if installed != oldClient {
		t.Fatal("a rebuild installed a new client over a faulted storage")
	}
	// The poisoned peer was banned, so that stall's recovery WAS a rebuild
	// (a re-add needs no ban): Rebuilds=0 means its budget was given back.
	if stats := s.Stats(); stats.Rebuilds != 0 || stats.Stalls != 1 || stats.BannedIPs != 1 {
		t.Fatalf("stats=%+v, want the one stall, a banned peer and no rebuild spent", stats)
	}
}
