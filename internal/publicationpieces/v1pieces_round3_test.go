package publicationpieces

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

// ---- review round 2: node budget, PieceSource contract, binding capture,
// raw-vs-reserialized identity vector ----

// TestRawWalkIsBoundedByNodeBudgetNotOnlyBytesAndDepth: a shallow list of
// millions of empty dictionaries under an unused top-level key fits the byte
// and depth limits yet would cost hundreds of MiB if materialized. The walk
// counts nodes and refuses above MaxBencodeNodes, and it does not
// materialize unused top-level values at all, so a wide-but-admitted field
// costs nothing beyond the count.
func TestRawWalkIsBoundedByNodeBudgetNotOnlyBytesAndDepth(t *testing.T) {
	info := "d6:lengthi8e4:name5:a.bin12:piece lengthi8e6:pieces20:0123456789abcdef0123e"
	// 3M empty dicts = 6 MB, under MaxMetainfoBytes and depth 2.
	wide := "d4:info" + info + "1:x" + "l" + strings.Repeat("de", 3_000_000) + "ee"
	if len(wide) > MaxMetainfoBytes {
		t.Fatalf("fixture is %d bytes, must stay under the byte limit to isolate the node budget", len(wide))
	}
	mustRefuseAdmission(t, []byte(wide), rawHash(info), 0, 8)
	if _, err := BindV1File([]byte(wide), rawHash(info), 0, 8); !strings.Contains(err.Error(), "node budget") {
		t.Fatalf("err=%v, want the node-budget rule to be the one refusing", err)
	}
	// A wide unused field UNDER the budget is admitted, and nothing of it is
	// materialized: only the info dict is.
	narrow := "d4:info" + info + "1:x" + "l" + strings.Repeat("de", 10_000) + "ee"
	top, err := walkMetainfo([]byte(narrow))
	if err != nil {
		t.Fatalf("narrow fixture refused: %v", err)
	}
	if top.kept > 64 || top.nodes < 10_000 {
		t.Fatalf("kept=%d nodes=%d, want only the info dict's facts kept (<64 values) and the unused field counted", top.kept, top.nodes)
	}
	if top.keyCount != 2 || top.has("info") {
		t.Fatalf("top-level key count %d, want 2 (info and the unused field) and no key name retained", top.keyCount)
	}
	if b, err := BindV1File([]byte(narrow), rawHash(info), 0, 8); err != nil || b.Length() != 8 {
		t.Fatalf("narrow fixture: err=%v b=%+v, want admitted", err, b)
	}
}

// TestBindRefusesTooManyFiles: the files list is the one wide structure the
// info dict may carry and is materialized (its lengths are needed), so it has
// its own bound, below what the node budget alone would admit.
func TestBindRefusesTooManyFiles(t *testing.T) {
	n := MaxFiles + 1
	entry := "d6:lengthi0e4:pathl1:aee"
	info := "d5:filesl" + strings.Repeat(entry, n) + "e4:name1:n12:piece lengthi16e6:pieces20:0123456789abcdef0123e"
	if len(info) > MaxMetainfoBytes {
		t.Skipf("fixture of %d files is %d bytes, above the input limit", n, len(info))
	}
	mustRefuseAdmission(t, mustDoc2(rawDoc(t, info)), rawHash(info), 0, -1)
	if _, err := BindV1File(mustDoc2(rawDoc(t, info)), rawHash(info), 0, -1); !strings.Contains(err.Error(), "files") {
		t.Fatalf("err=%v, want the files bound to be the one refusing", err)
	}
}

func mustDoc2(doc []byte, _ metainfo.Hash) []byte { return doc }

// TestPieceSourceContractCheckerAcceptsAWellBehavedSourceAndRefusesBrokenOnes:
// VerifyPieceSourceContract is what the future cache adapter's test must
// run (under -race). It accepts a source that returns whole, correct and
// stable pieces and refuses one that returns wrong bytes or different bytes
// on a second call. A buffer modified AFTER ReadPiece returned — here
// injected on the checker's own goroutine through the settle hook, since a
// real asynchronous writer is a data race that the race detector, not this
// comparison, is authoritative for — is reported as such.
func TestPieceSourceContractCheckerAcceptsAWellBehavedSourceAndRefusesBrokenOnes(t *testing.T) {
	f, target := standard(t)
	b, _ := BindV1File(f.metainfo, f.infoHash, target, f.sizes[target])
	if err := VerifyPieceSourceContract(context.Background(), newMemPieces(f), b); err != nil {
		t.Fatalf("well-behaved source refused: %v", err)
	}
	corrupt := newMemPieces(f)
	corrupt.corruptByte(10)
	if err := VerifyPieceSourceContract(context.Background(), corrupt, b); err == nil || !errors.Is(err, ErrPieceMismatch) {
		t.Fatalf("corrupt source: err=%v, want ErrPieceMismatch", err)
	}
	drifting := &driftingSource{inner: newMemPieces(f)}
	if err := VerifyPieceSourceContract(context.Background(), drifting, b); err == nil || !strings.Contains(err.Error(), "second call") {
		t.Fatalf("drifting source: err=%v, want the second-call disagreement", err)
	}
	// A write after return, injected during the settle window.
	late := &lateWriteSource{inner: newMemPieces(f)}
	old := contractSettleHook
	contractSettleHook = func(_, _ int) { late.scribble() }
	defer func() { contractSettleHook = old }()
	if err := VerifyPieceSourceContract(context.Background(), late, b); err == nil || !strings.Contains(err.Error(), "after ReadPiece returned") {
		t.Fatalf("late-writing source: err=%v, want the after-return modification reported", err)
	}
	// The checker itself never asks for more than the pieces of the file's range.
	first, last := b.PieceRange()
	counting := newMemPieces(f)
	counting.calls = nil
	if err := VerifyPieceSourceContract(context.Background(), counting, b); err != nil {
		t.Fatal(err)
	}
	for _, idx := range counting.calls {
		if idx < first || idx > last {
			t.Fatalf("piece %d requested, outside the file's range [%d,%d]", idx, first, last)
		}
	}
}

// driftingSource returns different (but piece-consistent? no: wrong) bytes
// on the second call for a piece.
type driftingSource struct {
	inner *memPieces
	seen  map[int]int
}

func (s *driftingSource) ReadPiece(ctx context.Context, index int, buf []byte) error {
	if err := s.inner.ReadPiece(ctx, index, buf); err != nil {
		return err
	}
	if s.seen == nil {
		s.seen = map[int]int{}
	}
	s.seen[index]++
	if s.seen[index] > 1 {
		buf[0] ^= 0xff
	}
	return nil
}

// lateWriteSource keeps the buffer and can scribble on it after returning.
// With onCall and onPiece at zero every call arms it; set them to arm only
// the given 1-based call number of the given piece.
type lateWriteSource struct {
	inner   *memPieces
	last    []byte
	onCall  int
	onPiece int
	seen    map[int]int
}

func (s *lateWriteSource) ReadPiece(ctx context.Context, index int, buf []byte) error {
	if s.seen == nil {
		s.seen = map[int]int{}
	}
	s.seen[index]++
	if (s.onCall == 0 || s.onCall == s.seen[index]) && (s.onPiece == 0 || s.onPiece == index) {
		s.last = buf
	}
	return s.inner.ReadPiece(ctx, index, buf)
}

func (s *lateWriteSource) scribble() {
	if len(s.last) > 0 {
		s.last[len(s.last)-1] ^= 0xff
	}
}

// TestReaderBindingIsCapturedByValue: the reader works from its own copy of
// the binding. After the first Read the caller replaces the binding's value
// with another VALID binding of the same geometry but a different torrent
// (different infohash and piece hashes) and scribbles on the original
// hashes slice; the pass still validates every remaining piece against the
// ORIGINAL hashes and yields the ORIGINAL target's digest. Had the reader
// followed the pointer, the tail would have been judged by the other
// torrent's hashes.
func TestReaderBindingIsCapturedByValue(t *testing.T) {
	orig, target := standard(t)
	other := buildV1Seeded(t, 99, 13, 8, 5, 20, 6)
	if other.infoHash == orig.infoHash || bytes.Equal(other.target(target), orig.target(target)) || other.numPieces() != orig.numPieces() || other.offset(target) != orig.offset(target) {
		t.Fatal("fixture needs a second torrent with the same geometry and different bytes")
	}
	b, err := BindV1File(orig.metainfo, orig.infoHash, target, orig.sizes[target])
	if err != nil {
		t.Fatal(err)
	}
	swap, err := BindV1File(other.metainfo, other.infoHash, target, other.sizes[target])
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewV1PieceReader(context.Background(), b, newMemPieces(orig))
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 3)
	if n, err := io.ReadFull(r, buf); err != nil || n != 3 {
		t.Fatalf("first read n=%d err=%v", n, err)
	}
	// Scribble on the hashes slice of the binding the reader was built from
	// (the LAST piece's, still to be judged): a reader sharing the slice
	// would now refuse piece 3. Then replace the binding's value wholesale
	// with another valid binding of the same geometry and a different
	// torrent: a reader following the pointer would judge the tail by the
	// other torrent's hashes.
	b.hashes[b.last*metainfo.HashSize] ^= 0xff
	*b = *swap
	rest, err := readAll(r)
	if err != nil {
		t.Fatalf("pass failed after the caller swapped the binding: %v", err)
	}
	if want := orig.target(target); !bytes.Equal(append(buf, rest...), want) {
		t.Fatal("delivered bytes differ from the original target")
	}
	if d, ok := r.Observed(); !ok || string(d) != sha256Hex(orig.target(target)) {
		t.Fatalf("observed=%s ok=%t, want the ORIGINAL torrent's digest", d, ok)
	}
	if r.file.infoHash != orig.infoHash || b.InfoHash() != other.infoHash {
		t.Fatalf("reader hash=%s caller binding hash=%s, want the reader on the original and the caller's binding untouched", r.file.infoHash, b.InfoHash())
	}
	// Control: a fresh reader over the swapped binding judges by ITS hashes
	// and refuses the original torrent's bytes.
	r2, _ := NewV1PieceReader(context.Background(), b, newMemPieces(orig))
	if _, err := readAll(r2); !errors.Is(err, ErrPieceMismatch) {
		t.Fatalf("control reader err=%v, want the other torrent's hashes to refuse these bytes", err)
	}
}

// buildV1Seeded is buildV1 with an explicit seed, for a distinct torrent of
// the same shape.
func buildV1Seeded(t *testing.T, seed1, seed2 uint64, pieceLength int64, sizes ...int64) *v1Fixture {
	return buildV1WithSeed(t, seed1, seed2, pieceLength, sizes...)
}

// TestLiteralVectorWithEmptySourceDistinguishesRawFromReserializedHash: a
// single-file v1 info dict carrying `source` present and EMPTY. The typed
// decoder accepts it and drops it on re-encoding (`source,omitempty`), so the
// reserialized info dict — and its infohash — differ from the raw one. The
// infohash and piece hashes below were computed OUTSIDE the Go library
// (Python hashlib.sha1 over these exact bytes) and pinned here: the binding
// accepts the raw identity and refuses the reserialized one, which proves
// the identity is taken from the raw bytes, never from a re-serialization.
func TestLiteralVectorWithEmptySourceDistinguishesRawFromReserializedHash(t *testing.T) {
	content := []byte("ABCDEFGH" + "IJKLMNOP" + "QR")
	// Piece hashes: sha1("ABCDEFGH"), sha1("IJKLMNOP"), sha1("QR") — pinned.
	const pieces = "\xc1\x5e\xb4\xb5\x5b\xd0\x00\xf4\xa8\x76\xc1\xd7\x15\xbe\xe4\x2e\x62\xb3\xe5\x76\x21\x5b\xa4\x72\x79\xe7\xfd\xd4\x61\x99\xe7\x67\xad\xc6\x5f\xaf\xdd\x9d\x73\x81\x45\xe7\xa1\xc3\x79\xc7\x1e\x4d\xa5\xab\x94\x44\x0d\xd4\xaa\x11\xf6\x96\x5d\x70"
	if len(pieces) != 60 {
		t.Fatal("pinned pieces must be 60 bytes")
	}
	info := "d6:lengthi18e4:name5:s.bin10:name.utf-85:s.bin12:piece lengthi8e6:pieces60:" + pieces + "7:privatei1e6:source0:e"
	// Pinned: sha1(info) computed with Python's hashlib.
	const pinnedInfoHash = "2a3202b2e474170b06737ec1675e4d8a37ff347d"
	// Pinned: sha1 of the typed re-encoding (source omitted).
	const reserializedInfoHash = "5838e93642782d693106d0e393cdd6e521189e4e"

	want := hashFromHex(t, pinnedInfoHash)
	reserialized := hashFromHex(t, reserializedInfoHash)
	doc := []byte("d4:info" + info + "e")
	b, err := BindV1File(doc, want, 0, 18)
	if err != nil || b == nil || b.InfoHash() != want {
		t.Fatalf("raw identity refused: err=%v b=%+v, want the pinned raw infohash accepted", err, b)
	}
	// The reserialized identity is refused: the raw bytes are what's hashed.
	if err := mustRefuseIdentity(doc, reserialized); err == nil || !strings.Contains(err.Error(), "not the approved identity") {
		t.Fatalf("reserialized identity: err=%v, want it refused as not the approved identity", err)
	}
	// And the two encodings really differ (the vector distinguishes them).
	mi, err := metainfo.Load(bytes.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := mi.UnmarshalInfo()
	if err != nil {
		t.Fatal(err)
	}
	re, err := bencode.Marshal(&decoded)
	if err != nil {
		t.Fatal(err)
	}
	if string(re) == info || !strings.Contains(string(info), "6:source0:") || strings.Contains(string(re), "source") {
		t.Fatalf("re-encoding %q does not drop the empty source the raw info carries", re)
	}
	// The library hashes the PRESERVED raw bytes, so its hash is the raw one;
	// the reserialized identity is the hash of the re-encoded bytes, which the
	// binding must refuse.
	if got := mi.HashInfoBytes(); got != want {
		t.Fatalf("library hash of the raw doc %s, want the pinned raw hash %s", got, want)
	}
	if got := metainfo.HashBytes(re); got != reserialized {
		t.Fatalf("hash of the re-encoded info %s, want the pinned reserialized hash %s", got, reserialized)
	}
	if err := mustRefuseIdentity(doc, metainfo.HashBytes(re)); err == nil || !strings.Contains(err.Error(), "not the approved identity") {
		t.Fatalf("re-encoded identity: err=%v, want it refused", err)
	}
	// End to end over the pinned bytes.
	src := &memPieces{f: &v1Fixture{pieceLength: 8, total: 18, data: content, sizes: []int64{18}}, data: bytes.Clone(content), missing: map[int]bool{}, lazy: map[int]bool{}, torn: map[int]bool{}, fill: true, complete: make([]bool, 3)}
	r, err := NewV1PieceReader(context.Background(), b, src)
	if err != nil {
		t.Fatal(err)
	}
	got, err := readAll(r)
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("read %d bytes err=%v", len(got), err)
	}
	if d, ok := r.Observed(); !ok || string(d) != sha256Hex(content) {
		t.Fatalf("observed=%s ok=%t, want the oracle", d, ok)
	}
	if err := VerifyPieceSourceContract(context.Background(), src, b); err != nil {
		t.Fatalf("contract: %v", err)
	}
}

// hashFromHex decodes a pinned infohash; no library hashing is involved.
func hashFromHex(t *testing.T, s string) metainfo.Hash {
	t.Helper()
	raw, err := hex.DecodeString(s)
	if err != nil || len(raw) != metainfo.HashSize {
		t.Fatalf("pinned hash %q: %v", s, err)
	}
	var h metainfo.Hash
	copy(h[:], raw)
	return h
}

func mustRefuseIdentity(doc []byte, hash metainfo.Hash) error {
	b, err := BindV1File(doc, hash, 0, 18)
	if err == nil {
		return fmt.Errorf("binding %+v accepted under hash %s", b, hash)
	}
	return err
}
