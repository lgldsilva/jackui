package publicationstream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/anacrolix/torrent"
)

// ErrPieceUnavailable: a whole piece could not be served (the attempt was
// cancelled, the piece stalled, the Source closed, or the bounded cache
// failed to read it). The wrapped error says which.
var ErrPieceUnavailable = errors.New("torrent piece could not be served whole")

// errPieceStalled is the cause recorded on a piece read that got no piece
// within the Source's stall timeout.
var errPieceStalled = errors.New("piece read stalled")

// PieceReader serves WHOLE pieces of the Source's torrent, by index, from the
// bounded cache: the piece's bytes over the CONCATENATION of every file, so a
// piece that straddles a file boundary carries both neighbours' bytes. It is
// the torrent-side half of the publicationpieces PieceSource adapter
// (internal/publicationpiecesstream), reached outside tests only through
// internal/publicationbridge, which nothing in the server constructs.
//
// # What a call guarantees
//
// ReadPiece(ctx, i, buf) fills buf with exactly piece i and returns nil, or
// returns an error wrapping ErrPieceUnavailable and writes nothing it claims.
// buf must be exactly the piece's EFFECTIVE length (PieceLen(i): the short
// last piece included); a wrong index or buffer length is ErrAdmission and
// reads nothing. Every write to buf completes before ReadPiece returns; the
// buffer is never retained or written afterwards — the bytes are copied
// straight from the cache by the torrent reader inside the call. Pieces may be
// requested in any order and more than once; the reader keeps no buffer of
// its own, what it serves is the bounded cache.
//
// # Isolation
//
// The piece reader shares the Source's single active slot with Body: one of
// the two at a time, the other gets ErrBusy. Close releases the slot, is safe
// to call more than once from any goroutine, and returns only after a Read in
// progress has returned. Source.Close ends every piece reader.
//
// # Cancellation and stalls
//
// A read waits under three contexts: the attempt's (OpenPieceReader), the
// call's (ctx) and a stall deadline of the Source's StallTimeout (in swarm
// mode, SwarmConfig.StallTimeout: discovery may take minutes). Whichever
// ends first ends the read: the attempt cancelled or the Source closed is
// reported as ErrClosed / the context's error, a stall as ErrStalled. The
// stall clock is per PIECE: like Body.Read, a read returns only when its
// piece is complete, so chunk-level progress does not rearm it. Unlike Body
// there is NO stall recovery here (no re-add, no client rebuild): a stalled
// piece fails fast and the caller decides. Cancellation is cooperative with
// the torrent reader's wait, not with a cache ReadAt in progress.
//
// # Memory
//
// The reader allocates nothing per piece beyond the torrent reader's own
// state: the piece bytes go straight from the on-disk cache into the caller's
// buffer. The memory that exists is the torrent client's (peer connections,
// in-flight chunks) and the filecache's index, bounded by the Source's
// Capacity accounting, not by this reader — see the package doc: Capacity is
// an admission bound, not a quota.
//
// The reader is not safe for concurrent ReadPiece calls.
type PieceReader struct {
	src          *Source
	ctx          context.Context // the attempt's; also ended by Source.Close and by Close
	cancel       context.CancelFunc
	stopSrcWatch func() bool
	// geometry, validated once at open for a pure-v1 torrent: the piece
	// count the files' total implies and the effective length of every piece.
	numPieces int
	total     int64

	mu        sync.Mutex
	r         torrent.Reader // over the WHOLE torrent
	active    int
	cycleDone chan struct{} // closed when active drops to zero while Close is waiting
	closed    bool
	closeDone chan struct{} // closed when Close has finished its cleanup
	closeOnce sync.Once
}

// OpenPieceReader starts a piece reader over the whole torrent, bound to ctx.
// It takes the Source's active slot (ErrBusy if a body or another piece
// reader holds it) and requests no piece until the first ReadPiece.
func (s *Source) OpenPieceReader(ctx context.Context) (*PieceReader, error) {
	if ctx == nil {
		return nil, ErrAdmission
	}
	s.mu.Lock()
	if s.closed || s.torrent == nil {
		s.mu.Unlock()
		return nil, ErrClosed
	}
	// Pure v1 only, BEFORE the slot is taken: the library addresses pieces
	// by the v2 file tree of a hybrid (and NumPieces follows it) while the
	// piece lengths here follow the v1 file list; the two disagree on any
	// hybrid whose v1 list is not aligned with the tree. The bridge over
	// publicationpieces refuses hybrids already; this is the direct API.
	// The geometry is validated here once: the piece count implied by the
	// files' total must be the count the hashes cover.
	np, total, err := s.pieceGeometryLocked()
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if ferr := s.storageFault(); ferr != nil {
		s.mu.Unlock()
		return nil, ferr
	}
	if s.active {
		s.mu.Unlock()
		return nil, ErrBusy
	}
	s.active = true
	s.mu.Unlock()
	t, ok := s.torrentHandle()
	if !ok {
		s.release()
		return nil, ErrClosed
	}
	r := t.NewReader()
	r.SetReadahead(s.readahead)
	pctx, cancel := context.WithCancel(ctx)
	p := &PieceReader{src: s, r: r, ctx: pctx, cancel: cancel, closeDone: make(chan struct{}), numPieces: np, total: total}
	p.stopSrcWatch = context.AfterFunc(s.ctx, cancel)
	return p, nil
}

// pieceGeometryLocked validates that the torrent is pure v1 and returns its
// piece count and total length. The caller holds s.mu.
func (s *Source) pieceGeometryLocked() (numPieces int, total int64, err error) {
	info := s.info
	if info.MetaVersion != 0 || info.HasV2() || info.FileTree.NumEntries() != 0 {
		return 0, 0, fmt.Errorf("%w: whole-piece reads need a pure v1 torrent (meta version %d, v2 %v)", ErrAdmission, info.MetaVersion, info.HasV2())
	}
	total = info.TotalLength()
	implied := (total + info.PieceLength - 1) / info.PieceLength
	if n := info.NumPieces(); int64(n) != implied {
		return 0, 0, fmt.Errorf("%w: v1 piece hashes cover %d pieces, the files' total %d implies %d", ErrAdmission, n, total, implied)
	}
	return int(implied), total, nil
}

// NumPieces is the torrent's piece count.
func (p *PieceReader) NumPieces() int {
	return p.numPieces
}

// PieceLength is the configured piece length.
func (p *PieceReader) PieceLength() int64 {
	return p.src.info.PieceLength
}

// PieceLen is the effective length of piece i: the configured length, except
// the short last piece.
func (p *PieceReader) PieceLen(i int) int64 {
	return min(p.PieceLength(), p.total-int64(i)*p.PieceLength())
}

// Context is the attempt's context: ended by the attempt that opened the
// reader, by Close and by Source.Close. A caller composing the reader with
// another pass binds that pass to it.
func (p *PieceReader) Context() context.Context { return p.ctx }

// ReadPiece fills buf with piece index whole, or fails. See the type doc.
func (p *PieceReader) ReadPiece(ctx context.Context, index int, buf []byte) error {
	if ctx == nil {
		return ErrAdmission
	}
	if index < 0 || index >= p.NumPieces() || int64(len(buf)) != p.PieceLen(index) {
		return fmt.Errorf("%w: piece %d with a %d-byte buffer (effective length %d, %d pieces)", ErrAdmission, index, len(buf), p.PieceLen(index), p.NumPieces())
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return ErrClosed
	}
	// The reader is taken under the lock that enters the cycle: Close never
	// drops it before the cycle ends, so this reference stays valid for the
	// whole call.
	r := p.r
	p.active++
	p.mu.Unlock()
	defer p.leaveCycle()
	// Three contexts end this read: the attempt (and the Source), the call,
	// and the stall deadline. The stall is a cause so it can be told from a
	// cancelled attempt.
	rctx, cancel := context.WithTimeoutCause(p.ctx, p.src.pieceStallTimeout(), errPieceStalled)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	stopFault := context.AfterFunc(p.src.faultCtx, cancel)
	defer stopFault()
	// One classification for both paths (blocked and completed): closed
	// state is read synchronously, never inferred from the async callback;
	// then the call's context, the attempt's, the Source's storage fault,
	// the stall deadline, and only then the read's own outcome.
	if err := p.classify(ctx, rctx, index, nil); err != nil {
		return err
	}
	r.SetContext(rctx)
	start := int64(index) * p.PieceLength()
	if _, err := r.Seek(start, io.SeekStart); err != nil {
		return p.classify(ctx, rctx, index, fmt.Errorf("seek to piece: %w", err))
	}
	// Every write into buf happens inside these reads, before returning. The
	// torrent reader copies from the cache; it does not retain the slice.
	if _, err := io.ReadFull(r, buf); err != nil {
		return p.classify(ctx, rctx, index, err)
	}
	return p.classify(ctx, rctx, index, nil)
}

// classify maps how a piece read ended. err is the read's own outcome (nil
// on success). The order is fixed and the same for a read that blocked and a
// read that completed: the reader or the Source closed (checked
// synchronously — the attempt context is cancelled by an asynchronous
// callback, so it is not consulted for this), the call's context (its own
// error: a deadline is DeadlineExceeded, a cancel is Canceled), the
// attempt's context, the Source's storage fault (terminal, and it refuses
// even a read that completed: Body checks the same order — closed, attempt,
// fault — before every read), the stall deadline (a piece that did not
// complete, or completed only after it, is a stall), then the read's error.
func (p *PieceReader) classify(ctx, rctx context.Context, index int, err error) error {
	if p.isClosed() || p.src.isClosed() {
		return ErrClosed
	}
	unavailable := func(cause error) error {
		return fmt.Errorf("%w: piece %d: %w", ErrPieceUnavailable, index, cause)
	}
	if cerr := ctx.Err(); cerr != nil {
		return unavailable(cerr)
	}
	if aerr := p.ctx.Err(); aerr != nil {
		return unavailable(aerr)
	}
	if ferr := p.src.storageFault(); ferr != nil {
		return unavailable(ferr)
	}
	if cause := context.Cause(rctx); errors.Is(cause, errPieceStalled) {
		return fmt.Errorf("%w: piece %d: %w: no complete piece within %s", ErrPieceUnavailable, index, ErrStalled, p.src.pieceStallTimeout())
	}
	if err != nil {
		return unavailable(err)
	}
	return nil
}

// Closed reports whether the Source has been closed (Source.Close).
func (s *Source) Closed() bool { return s.isClosed() }

func (s *Source) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (p *PieceReader) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

func (p *PieceReader) leaveCycle() {
	p.mu.Lock()
	p.active--
	if p.active == 0 && p.cycleDone != nil {
		close(p.cycleDone)
		p.cycleDone = nil
	}
	p.mu.Unlock()
}

// Close ends any read in progress (ErrClosed), waits for it to return, closes
// the torrent reader (which drops its piece requests) and releases the
// Source's slot. Safe more than once and from any goroutine; every caller
// returns with the same post-condition.
func (p *PieceReader) Close() error {
	p.mu.Lock()
	if p.closed {
		// A previous Close owns the cleanup; wait for it so every caller
		// returns with the same post-condition.
		done := p.closeDone
		p.mu.Unlock()
		<-done
		return nil
	}
	p.closed = true
	var cycle chan struct{}
	if p.active > 0 {
		cycle = make(chan struct{})
		p.cycleDone = cycle
	}
	p.mu.Unlock()
	p.cancel() // ends the attempt and the read in progress
	if cycle != nil {
		<-cycle
	}
	// Only now, with no read in progress, is the torrent reader dropped and
	// closed: a Read that holds the reference taken under the lock above has
	// returned.
	p.mu.Lock()
	r := p.r
	p.r = nil
	p.mu.Unlock()
	if r != nil {
		_ = r.Close()
	}
	if p.stopSrcWatch != nil {
		p.stopSrcWatch()
	}
	p.src.release()
	p.closeOnce.Do(func() { close(p.closeDone) })
	return nil
}
