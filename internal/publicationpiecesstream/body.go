package publicationpiecesstream

import (
	"context"
	"encoding/hex"
	"sync"

	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationpieces"
	"github.com/lgldsilva/jackui/internal/publicationstream"
)

// Body is the upload side of the bridge: a publicationintent.ProvenBody over
// one proven pass (Reader) of an Admitted file, for an upload that has NO
// prior digest (evidence mode torrent_v1_pieces). It adds no bytes and no
// proof of its own: it records, as the pass progresses, what the pass
// delivered and observed, so the contract can ask for the evidence after it
// closed the body. The Origin is derived from the Admitted file — the
// approved identity, index, offset and length bound before any I/O — and is
// a value the caller cannot change through the body.
//
// The upload boundary IS Body.Read: it is the only way to draw a byte from
// the pass. The Reader behind it is not exposed (there is no accessor), so
// nothing can drain the pass around the body, and the body counts the bytes
// IT delivered — Observed answers only when that count is the declared
// length AND the pass observed its digest. The publicationintent contract
// never wraps the body in a transforming reader (its ReadGuard refuses or
// allows a read; it cannot touch bytes), so what the provider reads is what
// the body counted.
//
// Observed answers with the pass's StreamDigest — the SHA-256 of the bytes
// DELIVERED, each out of a piece that hashed whole to the metainfo — and
// true ONLY when the body delivered exactly the declared size from byte zero
// with no terminal error, and the size asked IS the declared size. It is
// NOT an independent digest of the source (see the publicationpieces package
// doc), and on its own it proves no lease and no journal: only the
// Executor's journaling and exact-revision readback (publicationintent's
// observed.go) may close a publication on it. A pass that stopped short,
// failed, stalled or was cut by Close answers ("", false), before and after
// Close; a complete pass keeps answering the same digest after Close,
// however many times it is asked.
//
// Not safe for concurrent use: the provider reads the body, then the
// contract closes it and asks Observed; nobody else calls in between. Close
// is the Reader's Close: the pass ends, its footprint is dropped, the
// Source's slot and the budget reservation are returned.
type Body struct {
	r      *Reader
	origin publicationintent.OriginIdentity

	mu        sync.Mutex
	digest    publicationpieces.StreamDigest
	done      bool  // the pass observed a digest (exactly the file's bytes, no terminal error)
	delivered int64 // bytes THIS body returned from Read: the upload boundary's count
	srcErr    error // the pass's terminal error, captured before Close ended it
}

// OpenBody opens a pass over the admitted file and returns it as an upload
// body. It is OpenReader under the same refusals, in the same order (Bind,
// budget, slot), so a refusal leaves nothing behind. A nil ctx, src or
// budget is ErrInvalid.
func (a *Admitted) OpenBody(ctx context.Context, src *publicationstream.Source, budget *MemoryBudget) (*Body, error) {
	if a == nil {
		return nil, ErrInvalid
	}
	r, err := a.OpenReader(ctx, src, budget)
	if err != nil {
		return nil, err
	}
	f := a.file
	infoHash := f.InfoHash()
	return &Body{r: r, origin: publicationintent.OriginIdentity{
		InfoHash: hex.EncodeToString(infoHash[:]), FileIndex: f.FileIndex(), Offset: f.Offset(), Length: f.Length()}}, nil
}

// Origin is the identity of the admitted file the body serves, derived from
// the approved metainfo: a value, not a handle into the Admitted.
func (b *Body) Origin() publicationintent.OriginIdentity { return b.origin }

// Read is the upload boundary: it delivers the file's bytes, each from a
// proven piece, counts what it delivered and records what the pass observed
// as of that call. After Close every non-empty call returns
// publicationstream.ErrClosed.
func (b *Body) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.capture(n)
	return n, err
}

// Close ends the pass (Reader.Close). The evidence is captured BEFORE the
// pass is closed, so a complete pass keeps its digest and a pass that failed
// keeps its reason; a pass cut here — fewer bytes than the file — has no
// digest and no source failure to report.
func (b *Body) Close() error {
	b.capture(0)
	return b.r.Close()
}

// Observed implements publicationintent.ProvenBody: the pass's digest and
// true only for a complete pass over exactly size bytes, size being the
// declared length of the admitted file. Any other size, a partial pass, or a
// pass that failed answers ("", false).
func (b *Body) Observed(size int64) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	// done implies the pass delivered exactly origin.Length bytes, so the size
	// check is implied by the offset check; it is kept explicit on purpose.
	// The body's own count is what the provider read at this boundary. Both
	// must equal the size asked, which must be the declared length.
	if !b.done || size != b.origin.Length || b.delivered != size || b.srcErr != nil || !b.digest.Valid() {
		return "", false
	}
	return string(b.digest), true
}

// SourceError is the pass's own terminal error when it failed (peers
// absent, stall, a piece that did not hash): more precise than the
// provider's view of a body that stopped producing bytes. nil for a complete
// pass and for a pass that was merely cut short.
func (b *Body) SourceError() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.done {
		return nil
	}
	return b.srcErr
}

// capture adds n bytes just returned by Read to the body's boundary count
// and copies the pass's observable state into the body, so the evidence
// does not depend on the Reader staying open. The pass is read while no
// other Read is in progress (see the type doc); only Read passes n > 0,
// Close passes 0. Once the reader is closed, the verdict is NOT refreshed:
// ErrPassClosed/ErrClosed from then on say the BODY was closed, not that
// the pass failed — a pass merely cut short by Close must keep answering
// nil from SourceError, exactly what the closure captured while the reader
// was still open.
func (b *Body) capture(n int) {
	digest, done := b.r.Observed()
	err := b.r.Err()
	closed := b.r.isClosed()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.delivered += int64(n)
	if done {
		b.digest, b.done = digest, true
	}
	if b.done {
		b.srcErr = nil
	} else if !closed {
		b.srcErr = err
	}
}

// The contract Body serves; the per-read source error (SourceError) is an
// unexported publicationintent interface, checked there by type assertion.
var _ publicationintent.ProvenBody = (*Body)(nil)
