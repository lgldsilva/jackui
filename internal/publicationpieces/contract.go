package publicationpieces

import (
	"bytes"
	"context"
	"fmt"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

// Contract-settle window of VerifyPieceSourceContract: how long after each
// ReadPiece returns the buffer is watched for a late write.
const contractSettle = 20 * time.Millisecond

// The checker hands the source buffers that are NOT zeroed: a buffer that
// nobody wrote to must not reproduce a piece whose bytes are all zeros (or
// all of any single value). The two calls of a piece use different fill
// patterns, so a source that writes one call and not the other cannot pass
// both on the strength of the fill.
const (
	contractFillFirst  = 0xa5
	contractFillSecond = 0x5a
)

// contractSettleHook is a test seam invoked by settle — every settle window
// of VerifyPieceSourceContract — with the piece and the call number (1 or
// 2), on the checker's goroutine, after the window's snapshot and the check
// that precedes the window (the hash of the first call, the content
// comparison of the second) and before the window's wait. nil in
// production and for every real adapter; tests use it to inject a buffer
// modification that lands INSIDE the window, after that check, without
// introducing a data race. It does not run right after the copy: the copy
// is the first thing the checker does after ReadPiece returns, the hook
// comes later; see the order in VerifyPieceSourceContract's doc.
var contractSettleHook func(piece, call int)

// VerifyPieceSourceContract checks that source honours the PieceSource
// contract for every piece of file's range, and is the test the cache adapter
// (internal/publicationpiecesstream) must run — under the race detector, see below. For each piece:
//
//   - ReadPiece fills a buffer of the piece's effective length and returns
//     nil, and the bytes hash to the metainfo's piece hash (whole, correct);
//   - a second call, into another buffer, returns byte-identical content
//     (stable);
//   - no buffer changes across a settle window that follows a call: the
//     first call's buffer after the first call, and BOTH buffers after the
//     second call — each against its own reference (see the order below).
//     A write to the first buffer INSIDE the second call, which the
//     contract allows, is absorbed by that call's copy and is not a
//     failure, on the last piece included.
//
// The buffers are pre-filled with non-zero patterns (different for the two
// calls), so a source that returns nil without writing is refused by content
// even when the piece's true bytes are all zeros.
//
// # What the settle comparison does and does not prove
//
// The comparison is between SNAPSHOTS, and the order of operations is
// exact. First call: ReadPiece returns; the FIRST thing the checker does is
// copy the returned buffer — the snapshot; then it hashes THAT COPY
// against the metainfo; then the window (hook, wait); then it compares the
// buffer with the snapshot. Second call: ReadPiece returns into a second
// buffer; the first thing the checker does is copy — not the buffer just
// returned but the FIRST call's buffer, because the second call may have
// written to it (the contract allows a later call to touch a retained
// buffer) and that copy is the reference the first buffer's window is
// judged against; then it compares the SECOND buffer directly with the
// FIRST call's snapshot — the second buffer never gets a copy of its own,
// the snapshot that already hashed correctly is its reference; then the
// window; then two comparisons: the second buffer against the first
// snapshot, the first buffer against its own copy. So the two references
// of the second window are different objects, and a write to the first
// buffer inside the second call changes the second window's reference for
// it. The hash works from a copy; the content comparison reads the second
// buffer; the hook runs inside the window, after the hash or that
// comparison and before the wait.
//
// A window OPENS at its snapshot. The window CLOSES
// after contractSettle with a comparison against the buffer. It reports a
// buffer that ENDS the window different from how it was at the snapshot. A
// write that lands between the call's return and the snapshot (a copy of a
// few instructions) is absorbed into the snapshot — and that is only the
// buffer the call copies: the returned buffer after the first call, the
// FIRST buffer after the second. The SECOND buffer gets no copy of its own:
// a write to it in that interval that leaves it different from the first
// call's snapshot is refused by the content comparison that precedes its
// window, and one that leaves it equal is, by that comparison, harmless. A
// write inside the window that is undone before the closing comparison, a
// write that lands after the window, and a write after this function
// returned are all invisible to it. It is not a trace of every write, nor a proof that none
// exist, and it does not promise to detect every late write. Nor is it a check for concurrent
// writes, which are a data race rather than a controlled failure. The
// authoritative check for those is running this function (and the adapter's
// own tests) under `-race` while the adapter is exercised: the checker
// keeps the buffers of a piece and reads them after each call, so a write
// the exercised run performs outside a call while the checker is reading
// them is reported by the detector. The detector reports only the races
// the run exercises, during the run: a clean `-race` run proves that no
// access pair raced during that run, not that no write occurred while the
// checker was watching (a write nobody reads concurrently is not a race)
// and not that the source cannot write later. Neither check proves the
// absence of a post-return write; an adapter whose correctness depends on
// that must copy into a buffer it never touches again.
//
// # Cost
//
// The checker is separate from the reader and costlier: it holds four
// buffers of the CONFIGURED piece length (at most 4×MaxPieceLength = 256 MiB
// at the limit, whatever the effective piece length). Its allocations are
// two, separately: ONE time.Timer per check, reused by every window (nothing
// is allocated per window), and one piece hash per piece verified —
// hashPiece builds a reader, a SHA-1 state and the result, about 360 bytes
// on go1.27 — which is the price of checking the content, not of watching
// the buffer. It waits two settle windows (at least 40 ms) per piece of the
// file's range: minutes for a range of thousands of pieces. It observes the context between calls and
// inside the windows, so the adapter's test must give it a deadline
// (context.WithTimeout); it cannot interrupt a ReadPiece that blocks while
// ignoring the context.
//
// The returned error wraps ErrPieceMismatch for wrong bytes and names the
// piece; every other failure says which clause was broken.
func VerifyPieceSourceContract(ctx context.Context, source PieceSource, file *V1File) error {
	if ctx == nil || source == nil || !file.valid() {
		return ErrInvalid
	}
	first, last := file.PieceRange()
	bufs := contractBuffers{
		piece: make([]byte, file.pieceLength), snap: make([]byte, file.pieceLength),
		second: make([]byte, file.pieceLength), firstSnap: make([]byte, file.pieceLength),
	}
	timer := time.NewTimer(contractSettle)
	defer timer.Stop()
	for index := first; index <= last; index++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := verifyContractPiece(ctx, source, file, timer, index, bufs); err != nil {
			return err
		}
	}
	return nil
}

// contractBuffers are the checker's four piece-sized buffers: the first
// call's buffer and its snapshot, the second call's buffer and the first
// buffer's snapshot taken after the second call.
type contractBuffers struct {
	piece, snap, second, firstSnap []byte
}

// sized returns the buffers cut to the length of one piece.
func (b contractBuffers) sized(n int) contractBuffers {
	return contractBuffers{piece: b.piece[:n], snap: b.snap[:n], second: b.second[:n], firstSnap: b.firstSnap[:n]}
}

// verifyContractPiece runs both contract calls for one piece.
func verifyContractPiece(ctx context.Context, source PieceSource, file *V1File, timer *time.Timer, index int, all contractBuffers) error {
	b := all.sized(int(file.pieceLen(index)))
	want, ok := file.pieceHash(index)
	if !ok {
		return fmt.Errorf("%w: piece %d carries no v1 hash", ErrAdmission, index)
	}
	if err := contractFirstCall(ctx, source, timer, index, b, want); err != nil {
		return err
	}
	return contractSecondCall(ctx, source, timer, index, b)
}

// contractFirstCall is call 1: snapshotted the moment it returned, then
// judged whole and correct FROM the snapshot, then watched for the settle
// window.
func contractFirstCall(ctx context.Context, source PieceSource, timer *time.Timer, index int, b contractBuffers, want metainfo.Hash) error {
	fill(b.piece, contractFillFirst)
	if err := source.ReadPiece(ctx, index, b.piece); err != nil {
		return fmt.Errorf("piece %d: ReadPiece: %w", index, err)
	}
	copy(b.snap, b.piece) // the window's snapshot: first thing after the return
	if got := hashPiece(b.snap); !bytes.Equal(got[:], want[:]) {
		return fmt.Errorf("%w: piece %d (contract: bytes returned do not hash to the metainfo)", ErrPieceMismatch, index)
	}
	if err := settle(ctx, timer, index, 1); err != nil {
		return err
	}
	if !bytes.Equal(b.piece, b.snap) {
		return fmt.Errorf("piece %d: buffer modified after ReadPiece returned; the source must finish every write before returning", index)
	}
	return nil
}

// contractSecondCall is call 2: into a differently filled buffer,
// byte-identical to the first call's content. The copy taken first is of
// the FIRST buffer, not of the buffer just returned: the contract allows a
// later call to touch a retained buffer, so the first buffer may have been
// written to INSIDE this call, and this copy is the reference its window is
// judged against. The second buffer gets no copy of its own; it is compared
// directly with the first call's snapshot, which stays its reference for
// the window. Both buffers are then watched, each against its own
// reference.
func contractSecondCall(ctx context.Context, source PieceSource, timer *time.Timer, index int, b contractBuffers) error {
	fill(b.second, contractFillSecond)
	if err := source.ReadPiece(ctx, index, b.second); err != nil {
		return fmt.Errorf("piece %d: second call: %w", index, err)
	}
	copy(b.firstSnap, b.piece) // this window's snapshot: first thing after the return
	if !bytes.Equal(b.second, b.snap) {
		return fmt.Errorf("piece %d: second call returned different bytes", index)
	}
	if err := settle(ctx, timer, index, 2); err != nil {
		return err
	}
	if !bytes.Equal(b.second, b.snap) || !bytes.Equal(b.piece, b.firstSnap) {
		return fmt.Errorf("piece %d: buffer modified after ReadPiece returned (after the second call)", index)
	}
	return nil
}

// settle runs one contract-settle window: the hook (tests), then the wait
// on the checker's single reused timer, ended early by the context. On the
// context path the timer is stopped; the function returns right after, so
// the timer is never reset with a pending expiry.
func settle(ctx context.Context, timer *time.Timer, index, call int) error {
	if contractSettleHook != nil {
		contractSettleHook(index, call)
	}
	timer.Reset(contractSettle)
	select {
	case <-ctx.Done():
		timer.Stop()
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func fill(b []byte, c byte) {
	for i := range b {
		b[i] = c
	}
}
