package publicationstream

import (
	"context"
	"errors"
	"fmt"
	"io"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// Storage faults at the mutation point.
//
// The torrent library handles a failed chunk write by logging it and
// silently disabling downloads, and a failed piece promotion (MarkComplete)
// by logging it and marking the piece complete in memory anyway. Left alone,
// a full disk would surface as a stall, burn re-adds and rebuilds that hit
// the same full disk, and end as a generic read failure.
//
// Every client of a Source therefore runs over faultStorage: the first chunk
// write or promotion the storage refuses (an error, or a short write) is
// recorded as the Source's terminal fault, ErrStorage wrapping the storage's
// own error. Recording only cancels a context: nothing is closed from inside
// the storage callback. Readers watch that context, so a blocked read wakes
// and ends with the fault, and later bodies and piece readers are refused
// with it. A failed promotion never leaves a piece a reopened Source trusts:
// resource-piece completion requires the full piece length, and the cache
// re-hash on start drops anything else.

// newFaultState gives the Source its fault context. It is not derived from
// the Source's context: Close must not read as a storage fault.
func newFaultState() (context.Context, context.CancelCauseFunc) {
	return context.WithCancelCause(context.Background())
}

// recordStorageFault keeps the FIRST storage failure as the Source's
// terminal cause (later ones are the same full disk) and wakes the readers.
func (s *Source) recordStorageFault(op string, err error) {
	// Cancelled on EVERY call, so each failing write or promotion returns to
	// the library only after the Source is faulted (CancelCause keeps the
	// first cause); the flag only logs it once.
	s.faultCancel(fmt.Errorf("%w: %s: %w", ErrStorage, op, err))
	if !s.faultLogged.CompareAndSwap(false, true) {
		return
	}
	s.logger.Error("bounded storage refused a write; the source is failed", "op", op, "err", err.Error())
}

// storageFault is the Source's terminal storage failure, or nil.
func (s *Source) storageFault() error {
	if s.faultCtx == nil || s.faultCtx.Err() == nil {
		return nil
	}
	return context.Cause(s.faultCtx)
}

// faultStorage wraps a storage client so its pieces report write and
// promotion failures to the Source.
type faultStorage struct {
	storage.ClientImpl
	src *Source
}

func (c faultStorage) OpenTorrent(ctx context.Context, info *metainfo.Info, ih metainfo.Hash) (storage.TorrentImpl, error) {
	t, err := c.ClientImpl.OpenTorrent(ctx, info, ih)
	if err != nil {
		return t, err
	}
	if inner := t.Piece; inner != nil {
		t.Piece = func(p metainfo.Piece) storage.PieceImpl { return c.src.faultPiece(inner(p)) }
	}
	if inner := t.PieceWithHash; inner != nil {
		t.PieceWithHash = func(p metainfo.Piece, h g.Option[[]byte]) storage.PieceImpl {
			return c.src.faultPiece(inner(p, h))
		}
	}
	return t, nil
}

type faultPiece struct {
	storage.PieceImpl
	src *Source
}

// faultReaderPiece keeps the dedicated piece reader of the wrapped piece
// (resource pieces have one). Other optional interfaces are hidden — notably
// io.WriterTo, which resource pieces implement for hashing: the library then
// hashes through NewReader over the same chunks. That costs efficiency, not
// correctness.
type faultReaderPiece struct {
	faultPiece
	storage.PieceReaderer
}

func (s *Source) faultPiece(p storage.PieceImpl) storage.PieceImpl {
	fp := faultPiece{PieceImpl: p, src: s}
	if r, ok := p.(storage.PieceReaderer); ok {
		return faultReaderPiece{faultPiece: fp, PieceReaderer: r}
	}
	return fp
}

// errStorageClosed refuses a storage mutation the torrent library issues
// after Close: its connection goroutines may outlive Client.Close, and the
// cache must not change once the Source handed its disk reservation back.
// It is not a storage fault.
var errStorageClosed = errors.New("publicationstream: source closed; storage mutation refused")

// closeStorage waits for the mutations in flight and refuses every later one.
func (s *Source) closeStorage() {
	s.storeGate.Lock()
	s.storeClosed = true
	s.storeGate.Unlock()
}

// enterStorage admits a mutation, or reports false once Close fenced the
// storage; an admitted caller must call s.storeGate.RUnlock when done.
func (s *Source) enterStorage() bool {
	s.storeGate.RLock()
	if s.storeClosed {
		s.storeGate.RUnlock()
		return false
	}
	return true
}

func (p faultPiece) WriteAt(b []byte, off int64) (int, error) {
	if !p.src.enterStorage() {
		return 0, errStorageClosed
	}
	defer p.src.storeGate.RUnlock()
	n, err := p.PieceImpl.WriteAt(b, off)
	if err == nil && n < len(b) {
		err = io.ErrShortWrite
	}
	if err != nil {
		p.src.recordStorageFault("writing a chunk", err)
	}
	return n, err
}

// MarkNotComplete only removes data, but it is still a cache change the
// hasher may issue after Client.Close: it is fenced like the writes.
func (p faultPiece) MarkNotComplete() error {
	if !p.src.enterStorage() {
		return errStorageClosed
	}
	defer p.src.storeGate.RUnlock()
	return p.PieceImpl.MarkNotComplete()
}

func (p faultPiece) MarkComplete() error {
	if !p.src.enterStorage() {
		return errStorageClosed
	}
	defer p.src.storeGate.RUnlock()
	err := p.PieceImpl.MarkComplete()
	if err != nil {
		p.src.recordStorageFault("promoting a hashed piece", err)
	}
	return err
}
