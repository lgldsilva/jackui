// Package publicationpiecesstream is the integration layer between publicationstream (a bounded-cache torrent reader over loopback
// peers, or over the torrent's swarm in swarm mode) and publicationpieces (a v1 piece-proving reader over a PieceSource).
// It closes the two gaps the reviewers of those packages left open: a common
// envelope policy, and a PieceSource adapter over the real torrent reader.
//
// It is constructed only by internal/publicationbridge (the production
// ProvenStager of torrent_v1_pieces) and by tests. Nothing in cmd/ or the
// server constructs a bridge Stager and no configuration turns one on, so
// nothing reaches this package in a running server. Through the bridge, the
// Executor's observed cycle is tested end to end against a fake Drive
// (publicationdrive/bridge_e2e_test.go). Wiring it into the server is a
// later, explicit decision that must revisit every "not" below.
//
// # Envelope policy: an intersection, never a reconciliation
//
// The two packages read a .torrent differently. The raw structural bounds
// of publicationpieces (MaxMetainfoBytes, MaxBencodeNodes, depth, canonical
// bencode — CheckRawBounds) run FIRST, so no decoder that materializes what
// it decodes ever works on a document outside them; a refusal there is
// ErrPiecesPolicy even when the stream policy would refuse the document
// too. Then publicationstream admits the
// WHOLE document with the library's metainfo.Load (every top-level field typed
// decoded: `announce` as an integer is refused) and requires v1 info bytes;
// publicationpieces walks the raw bytes (top-level fields other than `info`
// are validated and skipped, so the same document binds) but is strict on the
// info dict itself (canonical, no v1 extensions such as `attr`, no duplicate
// keys, hash of the RAW info bytes). Admit runs BOTH and attributes each
// refusal to the policy that refused it (ErrStreamPolicy, ErrPiecesPolicy):
// a document reaches a piece reader only if both accept it. Nothing is
// rewritten to satisfy one of them — the bytes that bind are the bytes the
// Source was opened with, checked again by Admitted.Bind.
//
// # The adapter
//
// publicationstream.PieceReader serves WHOLE pieces of the torrent over its
// bounded cache — the concatenation of every file, so a piece straddling a
// file boundary carries both neighbours' bytes — and satisfies the
// publicationpieces.PieceSource contract structurally (every write into the
// caller's buffer completes before ReadPiece returns; the buffer is never
// retained). Admitted.OpenReader composes it with a publicationpieces
// V1PieceReader over one file: the pass emits only the file's bytes, each
// from a piece that hashed whole to the metainfo, and observes a
// StreamDigest (what was delivered — NOT an independent digest of the source;
// see the publicationpieces package doc). The adapter's tests run
// publicationpieces.VerifyPieceSourceContract over the real torrent reader
// under -race; that is the check the contract requires of an adapter, and it
// is narrower than "no late write" (see the checker's doc).
//
// # Cancellation, closed source, isolation
//
// A read waits under the attempt's context, the call's context and a stall
// deadline; whichever ends first ends the pass with no digest (a stall as
// ErrStalled, a closed Source as ErrClosed, a cancelled attempt as the
// context's error, a storage that refused a write or promotion as
// ErrStorage with the storage's cause). Reader.Close ends the PASS, not only the piece reader:
// the rest of a verified, partly delivered piece is never delivered, no
// digest is observed afterwards, a Read in progress is interrupted and
// waited for, and the budget reservation is returned only after the pass
// dropped everything it retained of its footprint (both piece buffers and
// its hash-block copy) — dropped, meaning no longer referenced and so
// COLLECTABLE; when the garbage collector reclaims it is not claimed here.
// The piece reader shares the Source's single
// active slot with publicationstream.Body: one of the two at a time. A cancelled attempt
// leaves the Source open; closing the Source ends every reader AT ONCE —
// its state is consulted by every Read and by Observed, not through the
// asynchronous context callback alone — but the Reader must still be closed
// to release the slot and the reservation. There is NO
// stall recovery here (no peer re-add, no client rebuild): a stalled piece
// fails at its stall deadline (in swarm mode SwarmConfig.StallTimeout, long
// enough for discovery). Cancellation is cooperative with the torrent reader's wait, not
// with a cache read in progress.
//
// # Memory: how a piece is bounded, and what the budget does and does not bound
//
// A piece is bounded BEFORE any buffer exists: publicationpieces.MaxPieceLength
// (64 MiB) caps the configured piece length at admission, and
// publicationstream requires a cache Capacity of at least four piece lengths
// (so a 64 MiB piece needs a 256 MiB cache). The memory a pass holds in
// PIECE BUFFERS is then exact and known at admission: a V1PieceReader
// allocates two buffers of the effective piece length at its first Read and
// copies the v1 hash block (20 bytes per piece of the torrent) at
// construction — publicationpieces.V1File.ReaderFootprint, which OpenReader
// reserves from a MemoryBudget BEFORE it takes the Source's slot or
// constructs anything, and returns exactly once at Close. A reader whose
// footprint does not fit is refused (ErrBudget): fail closed, not "try and
// see". Zero limit means unlimited; a negative limit refuses everything.
//
// What the budget bounds is the piece-buffer memory of the readers admitted
// under it — an admission bound, NOT a quota on the process. Outside it, and
// unaccounted here: the torrent client's own memory (peer connections,
// in-flight chunk buffers — bounded by the library's configuration, not by
// this package), the filecache index and the OS page cache over the cache
// directory (Capacity is an admission bound on cache accounting, not a hard
// cap on disk or on the memory the cache's pages occupy), the Admitted's
// copy of the document and hash block (at most publicationpieces.MaxMetainfoBytes
// per Admitted, shared by every reader it opens), and the caller's own
// buffers. A GLOBAL, hard memory quota over all of those is NOT implemented
// and is not claimed: it is not viable inside this slice because the client
// and the cache do not report their resident memory and their accounting is
// not an allocation bound. A caller that needs one must bound those at their
// own configuration (client buffers, Capacity) and treat this budget as the
// piece-buffer share only.
//
// # Not done here
//
// No wiring of its own: the Executor reaches it only through
// publicationbridge; StreamUpload (manifest mode) never does. No persisted
// state; no stall recovery; no
// manifest/ExternalDigest for the published bytes (the pass yields a
// StreamDigest, and a policy that needs an independent digest must not
// publish without one).
//
// # The upload side (Body)
//
// Body is the one link to an upload contract: it serves a Reader as a
// publicationintent.ProvenBody for the torrent_v1_pieces evidence mode,
// where the source has NO prior digest. It adds no proof: it records, as the
// pass progresses, the digest the pass observed and the bytes IT delivered
// through Read (the upload boundary; the Reader behind it is not exposed),
// so publicationintent.UploadObserved can take that evidence after it
// closed the body — and only then: a pass that did not end cleanly yields
// none. UploadObserved checks the body's Origin against the request before
// anything is read or sent, and on every restart. That evidence ALONE
// proves no lease, no journal and nothing about the receiver: it is what one
// body delivered. Through publicationintent's Executor (pieces mode) it is
// journaled under the intent lease (0015), the readback expectation is
// derived from that journal only, and the intent closes remote_verified only
// after a full readback of the exact revision matches (0017) — see
// publicationintent/observed.go. Outside tests only publicationbridge opens
// a Body, and nothing in the server constructs the bridge; the
// manifest_sha256 path is untouched.
package publicationpiecesstream

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sync"
	"sync/atomic"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/publicationpieces"
	"github.com/lgldsilva/jackui/internal/publicationsource"
	"github.com/lgldsilva/jackui/internal/publicationstream"
)

var (
	// ErrInvalid: a nil argument.
	ErrInvalid = publicationsource.ErrInvalid
	// ErrStreamPolicy: publicationstream's envelope policy refused the document.
	ErrStreamPolicy = publicationsource.ErrStreamPolicy
	// ErrPiecesPolicy: publicationpieces refused the document — its raw
	// structural bounds (bytes, nodes, depth, canonical bencode), run before
	// any other decoder, or its raw-walk policy over the info dict.
	ErrPiecesPolicy = publicationsource.ErrPiecesPolicy
	// ErrBinding: the open Source is not the admitted document.
	ErrBinding = publicationsource.ErrBinding
	// ErrBudget: the reader's piece-buffer footprint does not fit the memory budget.
	ErrBudget = publicationsource.ErrBudget
)

// Admitted is a .torrent that passed BOTH envelope policies, bound to one
// file under an approved infohash. It is pure data: no Source, no cache, no
// peer. Its File is a DEFENSIVE COPY of the publicationpieces binding every
// reader over it is judged by: the admitted target cannot be changed through
// the copy.
type Admitted struct {
	doc      []byte
	infoHash metainfo.Hash
	file     *publicationpieces.V1File
}

// Admit runs both envelope policies over doc, in the order a Source would
// meet them: publicationstream's whole-document load first (the Source
// refuses the document there before it opens any cache), then
// publicationpieces.BindV1File over the same bytes (the approved identity and
// the raw info dict), then a cross-check that the two readings agree on the
// file's geometry. Each refusal names the policy that refused it. Admit
// creates nothing and touches no I/O.
func Admit(doc []byte, approvedInfoHash metainfo.Hash, fileIndex int, size int64) (*Admitted, error) {
	if len(doc) == 0 {
		return nil, fmt.Errorf("%w: a metainfo document is required", ErrInvalid)
	}
	// The raw structural budgets (bytes, nodes, depth, canonical bencode) come
	// FIRST, before any decoder that materializes what it decodes: the
	// library's whole-document typed decode below never runs on a document
	// the bounds refuse. They are this package's limits, so a refusal is
	// ErrPiecesPolicy even when the stream policy would refuse the document
	// too.
	if err := publicationpieces.CheckRawBounds(doc); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPiecesPolicy, err)
	}
	_, info, err := publicationstream.AdmitMetainfo(doc)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStreamPolicy, err)
	}
	file, err := publicationpieces.BindV1File(doc, approvedInfoHash, fileIndex, size)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPiecesPolicy, err)
	}
	// The typed (library) view and the raw walk must agree on the file: the
	// Source serves bytes by the former and the pass proves them by the latter.
	files := info.UpvertedFiles()
	if file.FileIndex() >= len(files) || files[file.FileIndex()].TorrentOffset != file.Offset() ||
		files[file.FileIndex()].Length != file.Length() || info.PieceLength != file.PieceLength() ||
		info.NumPieces()*metainfo.HashSize != file.HashBlockBytes() {
		return nil, fmt.Errorf("%w: the library's view of file %d disagrees with the raw binding", ErrPiecesPolicy, file.FileIndex())
	}
	return &Admitted{doc: bytes.Clone(doc), infoHash: approvedInfoHash, file: file}, nil
}

// InfoHash is the approved v1 infohash the document was bound to.
func (a *Admitted) InfoHash() metainfo.Hash { return a.infoHash }

// File is a DEFENSIVE COPY of the publicationpieces binding: the identity
// every reader over this Admitted is judged by. Replacing or scribbling on
// the copy changes nothing about the admitted target — Bind and OpenReader
// keep judging against the binding captured at Admit.
func (a *Admitted) File() *publicationpieces.V1File { return a.file.Clone() }

// Footprint is the piece-buffer memory ONE reader over this Admitted holds
// while it exists (publicationpieces.V1File.ReaderFootprint): what
// OpenReader reserves from a MemoryBudget. See the package doc for what the
// budget does not bound.
func (a *Admitted) Footprint() int64 { return a.file.ReaderFootprint() }

// Metainfo is a copy of the admitted document.
func (a *Admitted) Metainfo() []byte { return bytes.Clone(a.doc) }

// Bind checks that src was opened over exactly the admitted document: same
// bytes, same infohash, same piece length and same file geometry. It fails
// closed with ErrBinding (wrapping the Source's own error for a closed
// Source) and reads no piece.
func (a *Admitted) Bind(src *publicationstream.Source) error {
	if a == nil || src == nil {
		return ErrInvalid
	}
	if src.InfoHash() != a.infoHash {
		return fmt.Errorf("%w: source infohash %s, admitted %s", ErrBinding, src.InfoHash(), a.infoHash)
	}
	// The infohash covers the info dict only: the same info under another
	// envelope (any top-level field) hashes the same, and is still refused.
	if !bytes.Equal(src.Metainfo(), a.doc) {
		return fmt.Errorf("%w: the source was opened over another document with the same infohash", ErrBinding)
	}
	if src.PieceLength() != a.file.PieceLength() {
		return fmt.Errorf("%w: source piece length %d, admitted %d", ErrBinding, src.PieceLength(), a.file.PieceLength())
	}
	f, err := src.File(context.Background(), a.file.FileIndex(), a.file.Length())
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBinding, err)
	}
	if f.Offset() != a.file.Offset() {
		return fmt.Errorf("%w: source places file %d at offset %d, admitted %d", ErrBinding, a.file.FileIndex(), f.Offset(), a.file.Offset())
	}
	return nil
}

// MemoryBudget bounds the piece-buffer memory of the readers admitted under
// it: an admission bound (a reader is refused when its footprint does not
// fit), not a quota on the process. Zero limit is unlimited; a negative
// limit refuses everything. SetLimit moves the bound for FUTURE admissions
// and revokes nothing held. Safe for concurrent use.
type MemoryBudget struct {
	limit atomic.Int64
	inUse atomic.Int64
}

// NewMemoryBudget returns a budget admitting up to limit bytes of reader
// footprints at a time (0: unlimited; negative: nothing).
func NewMemoryBudget(limit int64) *MemoryBudget {
	b := &MemoryBudget{}
	b.limit.Store(limit)
	return b
}

// Limit is the current bound (0: unlimited, negative: refuses everything).
func (b *MemoryBudget) Limit() int64 { return b.limit.Load() }

// InUse is the sum of the footprints held by live readers.
func (b *MemoryBudget) InUse() int64 { return b.inUse.Load() }

// SetLimit changes the bound for future admissions.
func (b *MemoryBudget) SetLimit(limit int64) { b.limit.Store(limit) }

// reserve charges n bytes and returns the function that gives them back
// exactly once. It fails closed (ErrBudget) without charging when n does
// not fit under the current bound. The compare-and-swap loop is what makes
// two readers racing for the last room admit exactly one.
func (b *MemoryBudget) reserve(n int64) (func(), error) {
	if n < 0 {
		return nil, fmt.Errorf("%w: a negative reservation %d", ErrBudget, n)
	}
	for {
		limit, used := b.limit.Load(), b.inUse.Load()
		if limit < 0 || (limit > 0 && used > limit-n) {
			return nil, fmt.Errorf("%w: %d bytes requested, %d of a limit of %d in use", ErrBudget, n, used, limit)
		}
		if b.inUse.CompareAndSwap(used, used+n) {
			var once sync.Once
			return func() { once.Do(func() { b.inUse.Add(-n) }) }, nil
		}
	}
}

// wrapPieceSource is a test seam: when non-nil it wraps the PieceSource the
// proving pass reads through. nil in production, so no call is recorded,
// counted or retained by the adapter unless a test installed a wrapper.
var wrapPieceSource func(publicationpieces.PieceSource) publicationpieces.PieceSource

// afterPassRead is a test seam: when non-nil at OpenReader, the Reader
// captures it (Reader.afterPassRead, immutable from then on) and its Read
// calls it with the pass's context and the pass's result right after
// pass.Read returned and BEFORE the final closed check takes the lock — the
// window a closure can land in. nil in production, so nothing is called,
// recorded or retained unless a test installed it. It is read ONLY at
// construction: a test may reset the package variable while a reader of a
// previous subtest is still finishing its last Read without that Read
// seeing nil or the next test's hook. A test holding the call there is
// released by the pass's context: Reader.Close and Source.Close commit their
// closed state first and cancel that context only afterwards, so a call
// released by it runs its final check only once the closure is committed.
var afterPassRead func(ctx context.Context, n int, err error)

// Reader is one proven pass of an Admitted file over a publicationstream
// Source: an io.Reader whose bytes come only from pieces hashed whole against
// the metainfo (publicationpieces.V1PieceReader over the Source's
// publicationstream.PieceReader). It holds the Source's single active slot
// and a MemoryBudget reservation until Close. Not safe for concurrent reads.
//
// Close ends the PASS, not only the piece reader: the rest of a piece already
// verified and partly delivered is never delivered, no digest is observed
// afterwards (read Observed before Close), and the reservation is returned
// only after the pass has dropped its buffers. Close interrupts a Read in
// progress and returns only after it has returned. Source.Close ends the
// pass the same way (the pass is bound to the piece reader's context); the
// Reader must still be closed to release the slot and the reservation.
type Reader struct {
	pr      *publicationstream.PieceReader
	pass    *publicationpieces.V1PieceReader
	release func()
	once    sync.Once
	source  *publicationstream.Source
	passCtx context.Context // the pass's context (derived from the piece reader's); ended by cancel
	// afterPassRead is the test seam captured at OpenReader (see the package
	// variable); nil unless a test installed one before the reader existed.
	afterPassRead func(ctx context.Context, n int, err error)
	cancel        context.CancelFunc // ends the pass's context

	mu        sync.Mutex
	closed    bool
	active    int           // Read calls in progress
	cycleDone chan struct{} // closed when active drops to zero while Close is waiting
	closeDone chan struct{} // closed when Close has finished its whole cleanup
	closeOnce sync.Once

	// snap is what Observed, Err and Offset answer with, read under mu. The
	// pass's digest and error are refreshed by Read under the same lock once
	// the pass has returned, and by Close. offset is NOT read from the pass:
	// it is the count of the bytes Read RETURNED, advanced only by a call
	// the final check below accepted — a call the check refuses delivered
	// nothing, whatever the pass advanced — and Close leaves it as it is.
	// The pass itself is touched ONLY by Read (outside mu, while its cycle
	// is active) and by Close (under mu, with no cycle active): observers
	// never read it, so they neither race with a Read nor wait on one.
	// During a Read they answer as of its last return.
	snap readerSnapshot
}

// readerSnapshot is the pass's observable state as of its last completed
// call: the digest (and whether the pass had completed) and the terminal
// error, copied from the pass; and the bytes DELIVERED, counted by the
// adapter itself (see Reader.snap).
type readerSnapshot struct {
	digest publicationpieces.StreamDigest
	done   bool
	err    error
	offset int64
}

// OpenReader starts a pass over the admitted file on src, bound to ctx. In
// order, so a refusal leaves nothing behind: the Source must be the admitted
// document (Bind); the reader's footprint must fit the budget (ErrBudget,
// before the slot is taken or anything is allocated); the Source's slot must
// be free (publicationstream.ErrBusy); then the piece reader and the proving
// pass are constructed. A nil ctx, src or budget is ErrInvalid. The pass
// allocates its piece buffers at its first Read.
func (a *Admitted) OpenReader(ctx context.Context, src *publicationstream.Source, budget *MemoryBudget) (*Reader, error) {
	if a == nil || ctx == nil || src == nil || budget == nil {
		return nil, ErrInvalid
	}
	if err := a.Bind(src); err != nil {
		return nil, err
	}
	release, err := budget.reserve(a.Footprint())
	if err != nil {
		return nil, err
	}
	pr, err := src.OpenPieceReader(ctx)
	if err != nil {
		release()
		return nil, err
	}
	// The pass is bound to a context derived from the piece reader's (the
	// attempt, Close and Source.Close all end it) that THIS layer also owns:
	// Reader.Close cancels it first, so a Read blocked in a piece read ends
	// before the piece reader is closed under it.
	pctx, cancel := context.WithCancel(pr.Context())
	r := &Reader{pr: pr, release: release, source: src, passCtx: pctx, cancel: cancel, closeDone: make(chan struct{}), afterPassRead: afterPassRead}
	// The pass reads through the adapter itself (Reader.ReadPiece), so an
	// installed test wrapper sees every piece it requests.
	var pieces publicationpieces.PieceSource = r
	if wrapPieceSource != nil {
		pieces = wrapPieceSource(pieces)
	}
	pass, err := publicationpieces.NewV1PieceReader(pctx, a.file, pieces)
	if err != nil {
		cancel()
		_ = pr.Close()
		release()
		return nil, err
	}
	r.pass = pass
	return r, nil
}

// PieceSource is the adapter the pass reads through: the Source's whole-piece
// reader, satisfying publicationpieces.PieceSource. It is exposed for the
// contract check (VerifyPieceSourceContract) and for adapters over it; after
// Close every call returns publicationstream.ErrClosed. Nothing is recorded.
func (r *Reader) PieceSource() publicationpieces.PieceSource { return r }

// ReadPiece implements publicationpieces.PieceSource over the Source's piece
// reader: whole pieces, every write completing before the return. buf is
// never retained — neither here nor by publicationstream.PieceReader, which
// copies from its cache into it — so nothing of the pass's footprint is
// referenced by this adapter after Reader.Close (see V1PieceReader.Close for
// what that claim does and does not cover).
func (r *Reader) ReadPiece(ctx context.Context, index int, buf []byte) error {
	if r.isClosed() {
		return publicationstream.ErrClosed
	}
	return r.pr.ReadPiece(ctx, index, buf)
}

// Read implements io.Reader: the file's bytes, each from a proven piece.
// An empty read returns (0, nil) as always. After Close every other call
// returns publicationstream.ErrClosed with no bytes, and so does a call the
// Source's closure overtakes: the bytes the pass produced for it are not
// delivered and not counted (see Offset).
func (r *Reader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	r.mu.Lock()
	// The Source's state is consulted synchronously, here and before any
	// byte is handed out: its closure cancels the pass's context through an
	// asynchronous callback that may not have run yet, and the rest of a
	// piece already verified and buffered must not survive it.
	if r.closed || r.source.Closed() {
		r.mu.Unlock()
		return 0, publicationstream.ErrClosed
	}
	r.active++
	r.mu.Unlock()
	defer r.leaveCycle()
	// The pass reads outside r.mu: a blocked read must not hold it (Close
	// waits for the cycle, and the cycle's exit takes the lock).
	n, err := r.pass.Read(p)
	if r.afterPassRead != nil {
		r.afterPassRead(r.passCtx, n, err)
	}
	r.mu.Lock()
	// The snapshot is taken under the lock, with no other reader of the
	// pass: observers answer from it from now on.
	r.snapshotLocked()
	// A closed reader, or a Source closed under it — checked again before
	// success, since the read may have raced with the closure — is reported
	// as ErrClosed with no bytes, whatever the pass saw: its context is
	// cancelled by the same event, and "context canceled" would hide the
	// cause. The bytes the pass advanced in that call were not delivered, so
	// they are not counted: Offset is what Read returned, never more.
	closed := r.closed || r.source.Closed()
	if closed {
		r.snap.err = publicationstream.ErrClosed
		r.mu.Unlock()
		return 0, publicationstream.ErrClosed
	}
	r.snap.offset += int64(n)
	r.mu.Unlock()
	return n, err
}

// snapshotLocked copies the pass's digest, completion and terminal error
// into snap. The caller holds mu and knows no Read cycle is active (Close)
// or has just returned (Read). It leaves snap.offset alone: that count is
// the adapter's (bytes returned by Read), and a pass closed by Close still
// holds whatever it advanced to.
func (r *Reader) snapshotLocked() {
	r.snap.digest, r.snap.done = r.pass.Observed()
	r.snap.err = r.pass.Err()
}

// Observed is the pass's StreamDigest once it delivered exactly the file's
// bytes, all proven, and only while the reader and its Source are open; a
// partial, failed, cancelled or closed pass never yields one. Safe to call
// concurrently with Read and Close: it reads the snapshot taken at the
// pass's last completed call, never the pass, and never waits on a Read.
func (r *Reader) Observed() (publicationpieces.StreamDigest, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.source.Closed() {
		return "", false
	}
	return r.snap.digest, r.snap.done
}

// Err is the pass's terminal error, if any, as of its last completed call
// — ErrPassClosed once Close ended a pass that had not failed — or, until
// Close refreshes it, publicationstream.ErrClosed as of a Read that a
// closure overtook. Safe to call concurrently with Read and Close.
func (r *Reader) Err() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.snap.err
}

// Offset is the number of file bytes delivered so far — the bytes Read
// returned, counted by the adapter: a call refused by its final check
// (closed between the checks) adds nothing, even though the pass advanced,
// and Close keeps the count instead of copying the pass's. Safe to call
// concurrently with Read and Close; as of Read's last return.
func (r *Reader) Offset() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.snap.offset
}

// Close ends the pass and releases everything it holds, in this order: mark
// closed (no Read starts a cycle); cancel the pass's context (a Read in
// progress ends now); wait for that Read to return — WITHOUT the lock, which
// the cycle's exit must take; end the pass and drop everything it retained
// of its footprint (both piece buffers and the hash copy), under the same
// lock Observed/Err/Offset use, refreshing the digest and the error from
// the pass while the delivered-bytes count stays as the reads left it;
// close the piece reader (which releases the Source's slot); only then give
// the budget reservation back. Safe more than once and from any goroutine:
// every caller returns with the same post-condition.
func (r *Reader) Close() error {
	r.mu.Lock()
	if r.closed {
		done := r.closeDone
		r.mu.Unlock()
		<-done
		return nil
	}
	r.closed = true
	var cycle chan struct{}
	if r.active > 0 {
		cycle = make(chan struct{})
		r.cycleDone = cycle
	}
	r.mu.Unlock()
	r.cancel()
	if cycle != nil {
		<-cycle
	}
	r.mu.Lock()
	r.pass.Close() // the pass's terminal error from here on (ErrPassClosed unless it had failed); buffers and hash copy dropped
	r.snapshotLocked()
	r.mu.Unlock()
	_ = r.pr.Close()
	r.release()
	r.closeOnce.Do(func() { close(r.closeDone) })
	return nil
}

func (r *Reader) isClosed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closed
}

// leaveCycle ends one Read call's ownership; a Close waiting for it is
// released here, never earlier.
func (r *Reader) leaveCycle() {
	r.mu.Lock()
	r.active--
	if r.active == 0 && r.cycleDone != nil {
		close(r.cycleDone)
		r.cycleDone = nil
	}
	r.mu.Unlock()
}

var (
	_ publicationpieces.PieceSource = (*Reader)(nil)
	_ io.Reader                     = (*Reader)(nil)
)
