package publicationpieces

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

// ---- review round 1: overflow, limits, raw structure, buffer ownership,
// cancellation, zero binding, literal single-file ----

// rawDoc wraps a raw bencoded info dict into a metainfo document and
// returns the document with the infohash computed by the TEST over the raw
// literal info bytes (BEP 3: SHA-1 of the info dict) through the library's
// protocol hasher metainfo.HashBytes — a different path from
// MetaInfo.HashInfoBytes, which the implementation under test uses over the
// bytes its own decoder preserved.
func rawDoc(t *testing.T, info string) ([]byte, metainfo.Hash) {
	t.Helper()
	return []byte("d4:info" + info + "e"), rawHash(info)
}

// topDoc builds a full metainfo document by hand; the infohash is the SHA-1
// of the info substring, which must be the only `4:info` element.
func topDoc(t *testing.T, doc, info string) ([]byte, metainfo.Hash) {
	t.Helper()
	if !strings.HasPrefix(doc, "d4:info"+info) {
		t.Fatalf("doc %q does not embed the info dict", doc)
	}
	return []byte(doc), rawHash(info)
}

func rawHash(info string) metainfo.Hash { return metainfo.HashBytes([]byte(info)) }

func mustRefuseAdmission(t *testing.T, doc []byte, hash metainfo.Hash, index int, size int64) {
	t.Helper()
	b, err := BindV1File(doc, hash, index, size)
	if err == nil || b != nil {
		t.Fatalf("binding %+v accepted, want a refusal", b)
	}
	if !errors.Is(err, ErrAdmission) || errors.Is(err, ErrPieceMismatch) || errors.Is(err, ErrPieceUnavailable) || errors.Is(err, ErrInvalid) {
		t.Fatalf("err=%v, want an ErrAdmission refusal (not a piece verdict)", err)
	}
}

// onePieceInfo is a well-formed single-file info dict over 8 bytes of
// content with one 8-byte piece.
const onePieceInfo = "d6:lengthi8e4:name5:a.bin12:piece lengthi8e6:pieces20:0123456789abcdef0123e"

// TestBindRefusesLengthsThatOverflow: the sum of the file extents is
// checked at every addition, so a wrap-around can never turn into a small
// positive total that happens to match the number of piece hashes.
func TestBindRefusesLengthsThatOverflow(t *testing.T) {
	hashes := strings.Repeat("x", 20*8) // 8 hashes: a wrapped total of 62 would imply 8 pieces
	for _, c := range []struct {
		name  string
		files []string
		size  int64 // file 0's own length, so the size check passes and the SUM is what refuses
	}{
		{"wrap to positive", []string{"d6:lengthi9223372036854775807e4:pathl1:aee", "d6:lengthi9223372036854775807e4:pathl1:bee", "d6:lengthi64e4:pathl1:cee"}, math.MaxInt64},
		{"wrap to negative", []string{"d6:lengthi9223372036854775807e4:pathl1:aee", "d6:lengthi1e4:pathl1:bee"}, math.MaxInt64},
		{"wrap to zero", []string{"d6:lengthi9223372036854775807e4:pathl1:aee", "d6:lengthi9223372036854775807e4:pathl1:bee", "d6:lengthi2e4:pathl1:cee"}, math.MaxInt64},
		{"offset overflow on the third file", []string{"d6:lengthi4611686018427387903e4:pathl1:aee", "d6:lengthi4611686018427387903e4:pathl1:bee", "d6:lengthi4611686018427387904e4:pathl1:cee"}, 4611686018427387903},
	} {
		t.Run(c.name, func(t *testing.T) {
			info := "d5:filesl" + strings.Join(c.files, "") + "e4:name1:n12:piece lengthi8e6:pieces" + fmt.Sprint(len(hashes)) + ":" + hashes + "e"
			doc, hash := rawDoc(t, info)
			b, err := BindV1File(doc, hash, 0, c.size)
			if err == nil || b != nil || !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), "overflows") {
				t.Fatalf("b=%+v err=%v, want the total-length overflow refusal (a wrapped sum must never reach the geometry check)", b, err)
			}
		})
	}
	// Control: the same shape with small lengths binds (25 bytes → 4 pieces).
	info := "d5:filesl" + "d6:lengthi5e4:pathl1:aee" + "d6:lengthi20e4:pathl1:bee" + "e4:name1:n12:piece lengthi8e6:pieces80:" + strings.Repeat("x", 80) + "e"
	doc, hash := rawDoc(t, info)
	if b, err := BindV1File(doc, hash, 1, 20); err != nil || b.Length() != 20 {
		t.Fatalf("control binding err=%v b=%+v, want the small-length torrent accepted", err, b)
	}
}

// TestPieceIntersectionNeverOverflows: the intersection is computed from the
// EFFECTIVE piece length, so a torrent whose total sits near MaxInt64 with a
// large piece length — where pieceStart+pieceLength would wrap — still
// yields a range inside the piece. White-box: the geometry is impossible to
// materialize, so the binding is built by hand with the same invariants
// BindV1File establishes.
func TestPieceIntersectionNeverOverflows(t *testing.T) {
	const pieceLength = int64(1) << 40
	total := int64(math.MaxInt64)
	offset := total - 10
	index := int((offset) / pieceLength)
	f := &V1File{bound: true, index: 0, offset: offset, length: 10, pieceLength: pieceLength, total: total, first: index, last: index,
		hashes: bytes.Repeat([]byte{1}, 20*(index+1))}
	if pieceStart := int64(index) * pieceLength; pieceStart+pieceLength <= 0 {
		t.Logf("pieceStart+pieceLength wraps to %d as intended", pieceStart+pieceLength)
	}
	start, end := f.pieceIntersection(index)
	plen := f.pieceLen(index)
	if plen <= 0 || start < 0 || end > plen || end-start != 10 || start != offset-int64(index)*pieceLength {
		t.Fatalf("intersection [%d,%d) within a %d-byte piece, want the last 10 bytes", start, end, plen)
	}
	// A file spanning three pieces in the same geometry: head partial, one
	// whole, tail partial — all computed without pieceStart+pieceLength.
	span := &V1File{bound: true, pieceLength: pieceLength, total: total, offset: 5*pieceLength + 3, length: 2 * pieceLength, first: 5, last: 7}
	for _, c := range []struct {
		index      int
		start, end int64
	}{{5, 3, pieceLength}, {6, 0, pieceLength}, {7, 0, 3}} {
		if s, e := span.pieceIntersection(c.index); s != c.start || e != c.end {
			t.Fatalf("piece %d intersection [%d,%d), want [%d,%d)", c.index, s, e, c.start, c.end)
		}
	}
}

// TestBindEnforcesInputAndPieceLimits: the metainfo is bounded BEFORE it is
// decoded and the piece length is bounded before anything is allocated for
// it; a piece length within the limit but larger than the torrent allocates
// only the effective piece.
func TestBindEnforcesInputAndPieceLimits(t *testing.T) {
	// Input bound: a document above MaxMetainfoBytes is refused on its size
	// alone, whatever it contains.
	junk := MaxMetainfoBytes + 1
	doc := "d7:comment" + fmt.Sprint(junk) + ":" + strings.Repeat("j", junk) + "4:info" + onePieceInfo + "e"
	mustRefuseAdmission(t, []byte(doc), rawHash(onePieceInfo), 0, 8)
	if len(doc) <= MaxMetainfoBytes {
		t.Fatal("fixture is not above the input limit")
	}
	// Piece bound: MaxPieceLength+1 is refused; MaxPieceLength is admitted.
	tooBig := strings.Replace(onePieceInfo, "12:piece lengthi8e", fmt.Sprintf("12:piece lengthi%de", MaxPieceLength+1), 1)
	mustRefuseAdmission(t, mustDoc(rawDoc(t, tooBig)), rawHash(tooBig), 0, 8)
	atLimit := strings.Replace(onePieceInfo, "12:piece lengthi8e", fmt.Sprintf("12:piece lengthi%de", MaxPieceLength), 1)
	if b, err := BindV1File(mustDoc(rawDoc(t, atLimit)), rawHash(atLimit), 0, 8); err != nil || b.PieceLength() != MaxPieceLength {
		t.Fatalf("piece length at the limit: err=%v b=%+v, want admitted", err, b)
	}
}

func mustDoc(doc []byte, _ metainfo.Hash) []byte { return doc }

// TestReaderAllocatesOnlyTheEffectivePiece: a torrent of 18 bytes with the
// maximum piece length holds ONE short piece; the reader's buffers are sized
// by that effective piece, never by the configured piece length.
func TestReaderAllocatesOnlyTheEffectivePiece(t *testing.T) {
	f := buildV1(t, MaxPieceLength, 18)
	b, err := BindV1File(f.metainfo, f.infoHash, 0, 18)
	if err != nil {
		t.Fatal(err)
	}
	src := newMemPieces(f)
	r, err := NewV1PieceReader(context.Background(), b, src)
	if err != nil {
		t.Fatal(err)
	}
	if r.bufferedBytes() != 0 {
		t.Fatalf("%d bytes buffered before the first read, want none", r.bufferedBytes())
	}
	got, err := readAll(r)
	if err != nil || !bytes.Equal(got, f.data) {
		t.Fatalf("read %d bytes err=%v", len(got), err)
	}
	if r.bufferedBytes() != 2*18 || src.bufLens[0] != 18 {
		t.Fatalf("buffered=%d sourceBuf=%v, want two 18-byte buffers (source-facing and private copy) and an 18-byte request", r.bufferedBytes(), src.bufLens)
	}
	if d, ok := r.Observed(); !ok || string(d) != sha256Hex(f.data) {
		t.Fatalf("observed=%s ok=%t, want the oracle", d, ok)
	}
}

// TestBindRefusesAmbiguousRawStructure: the raw bencode is validated before
// the typed decode, so nothing the typed decoder would silently accept or
// overwrite gets through: duplicate or unsorted keys, `length` together with
// `files`, neither of them, a `file tree` even when empty, an explicit
// `meta version`, `piece layers` at the top level, unknown keys in the info
// dict or in a file entry, non-canonical integers and string lengths,
// trailing bytes, deep nesting, a pieces block that is not a multiple of 20,
// path elements that are empty, "." or ".." or contain a separator, an
// empty name and a private flag other than 0/1. Every case is bound with the
// infohash of ITS OWN info bytes, so the refusal is the structural one.
func TestBindRefusesAmbiguousRawStructure(t *testing.T) {
	pieces := "6:pieces20:0123456789abcdef0123"
	// multi builds a multi-file info dict: entries are file dicts, extra is
	// an optional additional key placed in sorted position (before "name").
	multi := func(entries string, extra string) string {
		return "d5:filesl" + entries + "e" + extra + "4:name1:n" + "12:piece lengthi8e" + pieces + "e"
	}
	// file is one well-formed 8-byte file entry (dict → length, path list).
	file := "d6:lengthi8e4:pathl5:a.bin3:foxee"
	for _, c := range []struct {
		name string
		doc  string // non-empty: a full document (top-level cases)
		info string
		want string // the rule the refusal must name
	}{
		{"duplicate key in info", "", "d6:lengthi8e4:name5:a.bin4:name5:b.bin12:piece lengthi8e" + pieces + "e", "duplicated or unsorted"},
		{"unsorted keys in info", "", "d6:lengthi8e4:name1:n" + pieces + "12:piece lengthi8ee", "duplicated or unsorted"},
		{"length and files together", "", multi(file, "6:lengthi8e"), "ambiguous"},
		{"neither length nor files", "", "d4:name1:n12:piece lengthi8e" + pieces + "e", "neither"},
		{"empty file tree present", "", "d9:file treede6:lengthi8e4:name1:n12:piece lengthi8e" + pieces + "e", "not part of a pure v1 info dict"},
		{"file tree key without a dict", "", "d9:file treei0e6:lengthi8e4:name1:n12:piece lengthi8e" + pieces + "e", "not part of a pure v1 info dict"},
		{"explicit meta version 0", "", "d6:lengthi8e12:meta versioni0e4:name1:n12:piece lengthi8e" + pieces + "e", "not part of a pure v1 info dict"},
		{"piece layers at the top level", "d4:info" + "d6:lengthi8e4:name1:n12:piece lengthi8e" + pieces + "e" + "12:piece layersd1:a1:bee", "d6:lengthi8e4:name1:n12:piece lengthi8e" + pieces + "e", "piece layers"},
		{"piece layers that is not a dictionary", "d4:info" + "d6:lengthi8e4:name1:n12:piece lengthi8e" + pieces + "e" + "12:piece layerslee", "d6:lengthi8e4:name1:n12:piece lengthi8e" + pieces + "e", "piece layers"},
		{"piece layers truncated at the end", "d4:info" + "d6:lengthi8e4:name1:n12:piece lengthi8e" + pieces + "e" + "12:piece layersd", "d6:lengthi8e4:name1:n12:piece lengthi8e" + pieces + "e", "admission"},
		{"empty piece layers with a meta version in info", "d4:info" + "d6:lengthi8e12:meta versioni2e4:name1:n12:piece lengthi8e" + pieces + "e" + "12:piece layersdee", "d6:lengthi8e12:meta versioni2e4:name1:n12:piece lengthi8e" + pieces + "e", "not part of a pure v1 info dict"},
		{"unknown key in info", "", "d7:comment3:abc6:lengthi8e4:name1:n12:piece lengthi8e" + pieces + "e", "not part of a pure v1 info dict"},
		{"unknown key in a file entry", "", multi("d4:attri1ee"+file, ""), `file 0 key "attr"`},
		{"non-canonical integer (leading zero)", "", "d6:lengthi8e4:name1:n12:piece lengthi08e" + pieces + "e", "leading zero"},
		{"non-canonical integer (negative zero)", "", "d6:lengthi-0e4:name1:n12:piece lengthi8e" + pieces + "e", "-0"},
		{"integer out of int64 range", "", "d6:lengthi8e4:name1:n12:piece lengthi9223372036854775808e" + pieces + "e", "does not fit"},
		{"negative length", "", "d6:lengthi-8e4:name1:n12:piece lengthi8e" + pieces + "e", "non-negative"},
		{"string length with a leading zero", "", "d4:name1:n04:name6:lengthi8e12:piece lengthi8e" + pieces + "e", "leading zero"},
		{"trailing bytes after the document", "d4:info" + "d6:lengthi8e4:name1:n12:piece lengthi8e" + pieces + "eex", "d6:lengthi8e4:name1:n12:piece lengthi8e" + pieces + "e", "trailing"},
		{"nesting deeper than the limit", "d4:info" + "d6:lengthi8e4:name1:n12:piece lengthi8e" + pieces + "e" + "1:x" + strings.Repeat("l", 9) + strings.Repeat("e", 9), "d6:lengthi8e4:name1:n12:piece lengthi8e" + pieces + "e", "nesting"},
		{"pieces not a multiple of 20", "", "d6:lengthi8e4:name1:n12:piece lengthi8e6:pieces19:0123456789abcdef012e", "20-byte"},
		{"pieces empty", "", "d6:lengthi8e4:name1:n12:piece lengthi8e6:pieces0:e", "non-empty byte string"},
		{"path element empty", "", multi("d6:lengthi8e4:pathl5:a.bin0:ee", ""), "invalid element"},
		{"path element ..", "", multi("d6:lengthi8e4:pathl2:..5:a.bin3:foxee", ""), "invalid element"},
		{"path element .", "", multi("d6:lengthi8e4:pathl1:.5:a.bin3:foxee", ""), "invalid element"},
		{"path element contains a separator", "", multi("d6:lengthi8e4:pathl4:a/bc5:a.bin3:foxee", ""), "invalid element"},
		{"path missing", "", multi("d6:lengthi8ee", ""), "has no path"},
		{"name empty", "", "d6:lengthi8e4:name0:12:piece lengthi8e" + pieces + "e", "name"},
		{"private is not 0 or 1", "", "d6:lengthi8e4:name1:n12:piece lengthi8e" + pieces + "7:privatei2ee", "private"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var doc []byte
			var hash metainfo.Hash
			if c.doc == "" {
				doc, hash = rawDoc(t, c.info)
			} else {
				doc, hash = topDoc(t, c.doc, c.info)
			}
			b, err := BindV1File(doc, hash, 0, 8)
			if err == nil || b != nil || !errors.Is(err, ErrAdmission) {
				t.Fatalf("binding %+v err=%v, want an ErrAdmission refusal", b, err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err=%q does not name the rule %q", err, c.want)
			}
		})
	}
	// Controls: pure v1 variants that ARE accepted and bound by their raw hash.
	for _, c := range []struct {
		name  string
		info  string
		index int
		size  int64
	}{
		{"private flag", "d6:lengthi8e4:name1:n12:piece lengthi8e" + pieces + "7:privatei1ee", 0, 8},
		{"name.utf-8 and source", "d6:lengthi8e4:name1:n10:name.utf-86:\xc3\xa1.bin12:piece lengthi8e" + pieces + "6:source3:abce", 0, 8},
		// 16 bytes with 16-byte pieces: one piece, one hash.
		{"zero-length non-target file", "d5:filesld6:lengthi0e4:pathl1:zee" + file + "e4:name1:n12:piece lengthi16e6:pieces20:0123456789abcdef0123e", 1, 8},
		{"sorted files without length", multi(file, ""), 0, 8},
	} {
		t.Run("accepts/"+c.name, func(t *testing.T) {
			doc, hash := rawDoc(t, c.info)
			b, err := BindV1File(doc, hash, c.index, c.size)
			if err != nil || b == nil || b.InfoHash() != hash || b.Length() != c.size {
				t.Fatalf("err=%v b=%+v, want the pure v1 variant bound by its raw hash", err, b)
			}
		})
	}
}

// TestLiteralSingleFileTorrentBindsByItsRawInfoHash: a hand-written v1
// single-file torrent in the `length` representation (no `files` list), with
// three pieces (8, 8 and 2 bytes) whose SHA-1 hashes and whose infohash are
// computed by the test from the literal bytes — never through the library —
// binds, reads back exactly and observes the oracle digest. The typed Info
// the library decodes re-encodes byte-for-byte to the literal (asserted), so
// an implementation that hashed a re-serialization instead of the raw info
// bytes would be caught here only through the independent SHA-1 comparison;
// a field the typed decoder accepts but drops does not exist, and unknown
// keys (e.g. `comment`) make the typed decode fail closed instead.
func TestLiteralSingleFileTorrentBindsByItsRawInfoHash(t *testing.T) {
	content := []byte("ABCDEFGH" + "IJKLMNOP" + "QR") // 18 bytes: two full pieces, a 2-byte last piece
	// Piece hashes by the protocol's own v1 hasher over the literal bytes.
	pieceHash := func(b []byte) string {
		h, err := metainfo.GeneratePieces(bytes.NewReader(b), int64(len(b)), nil)
		if err != nil || len(h) != 20 {
			t.Fatalf("piece hash: %x %v", h, err)
		}
		return string(h)
	}
	pieces := pieceHash(content[:8]) + pieceHash(content[8:16]) + pieceHash(content[16:])
	info := "d6:lengthi18e4:name5:s.bin10:name.utf-85:s.bin12:piece lengthi8e6:pieces" + fmt.Sprint(len(pieces)) + ":" + pieces + "7:privatei1ee"
	doc, hash := rawDoc(t, info)
	if hash == (metainfo.Hash{}) {
		t.Fatal("literal infohash is zero")
	}
	b, err := BindV1File(doc, hash, 0, int64(len(content)))
	if err != nil {
		t.Fatalf("literal single-file torrent refused: %v", err)
	}
	if first, last := b.PieceRange(); b.Offset() != 0 || first != 0 || last != 2 || b.InfoHash() != hash {
		t.Fatalf("offset=%d range=[%d,%d] hash=%s, want 0 [0,2] %s", b.Offset(), first, last, b.InfoHash(), hash)
	}
	// The identity is the hash of the RAW bytes: binding the same content
	// under the library's own re-encoding of the typed Info is only valid
	// because that re-encoding is byte-identical here — assert it, so a
	// future change that drops a field shows up.
	mi, err := metainfo.Load(bytes.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := mi.UnmarshalInfo()
	if err != nil {
		t.Fatal(err)
	}
	reencoded, err := bencode.Marshal(&decoded)
	if err != nil || string(reencoded) != info {
		t.Fatalf("typed re-encoding differs from the literal: %q vs %q (%v)", reencoded, info, err)
	}
	if mi.HashInfoBytes() != hash {
		t.Fatalf("library infohash %s differs from the test's SHA-1 of the raw info bytes %s", mi.HashInfoBytes(), hash)
	}
	// A wrong identity is refused even for the same bytes.
	mustRefuseAdmission(t, doc, rawHash(onePieceInfo), 0, 18)
	// Read it back through an in-memory source built from the literal.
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
		t.Fatalf("observed=%s ok=%t, want the oracle %s", d, ok, sha256Hex(content))
	}
}

// retainingSource keeps the buffer handed to it, like a cache-backed
// adapter that retains a reference to its piece page.
type retainingSource struct {
	inner *memPieces
	last  []byte
}

func (s *retainingSource) ReadPiece(ctx context.Context, index int, buf []byte) error {
	s.last = buf
	return s.inner.ReadPiece(ctx, index, buf)
}

// TestReaderEmitsFromAPrivateCopyNotTheSourceBuffer: the source keeps the
// buffer it filled and scribbles on it between two Read calls while the
// piece's slice is still being consumed. The bytes delivered afterwards are
// the proven ones (from the reader's private copy) and the digest is the
// oracle's; the source's buffer is never what the caller sees.
func TestReaderEmitsFromAPrivateCopyNotTheSourceBuffer(t *testing.T) {
	f, target := standard(t)
	want := f.target(target)
	b, _ := BindV1File(f.metainfo, f.infoHash, target, f.sizes[target])
	src := &retainingSource{inner: newMemPieces(f)}
	r, _ := NewV1PieceReader(context.Background(), b, src)
	var got []byte
	buf := make([]byte, 4)
	// piece 0 → 3 target bytes, piece 1 → 8 (consumed 4 + 4, with the
	// scribble in between), pieces 2–3 → the rest.
	for step := 0; step < 6; step++ {
		n, err := r.Read(buf)
		if err != nil {
			t.Fatalf("step %d: %v", step, err)
		}
		got = append(got, buf[:n]...)
		if step == 1 && len(src.last) > 0 {
			for i := range src.last {
				src.last[i] ^= 0xff
			}
		}
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("delivered bytes differ from the target after the source scribbled on its buffer")
	}
	rest, err := readAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(append(got, rest...), want) {
		t.Fatal("delivered bytes differ from the target")
	}
	if d, ok := r.Observed(); !ok || string(d) != sha256Hex(want) {
		t.Fatalf("observed=%s ok=%t, want the oracle", d, ok)
	}
	if &src.last[0] == &got[0] {
		t.Fatal("the caller was handed the source's buffer")
	}
}

// cancelingSource fills the buffer correctly and then cancels the attempt
// (or lets its deadline pass) before returning success.
type cancelingSource struct {
	inner  *memPieces
	cancel func()
	sleep  time.Duration
	hit    int
}

func (s *cancelingSource) ReadPiece(ctx context.Context, index int, buf []byte) error {
	if err := s.inner.ReadPiece(ctx, index, buf); err != nil {
		return err
	}
	s.hit++
	if s.cancel != nil {
		s.cancel()
	}
	if s.sleep > 0 {
		time.Sleep(s.sleep)
	}
	return nil
}

// TestReaderCancellationIsCheckedBeforeEmittingAndAfterTheSourceReturns: the
// context is consulted when a piece is requested, after the source returns
// (even with success) and immediately before bytes are handed out. Delivery
// of the last byte is the completion point: a cancel before it ends the pass
// with the context's error, no digest and no byte from the unproven piece; a
// cancel after it leaves the digest in place and further reads return EOF.
func TestReaderCancellationIsCheckedBeforeEmittingAndAfterTheSourceReturns(t *testing.T) {
	f, target := standard(t)
	want := f.target(target)
	bind := func(t *testing.T) *V1File {
		b, err := BindV1File(f.metainfo, f.infoHash, target, f.sizes[target])
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	t.Run("source fills then cancels and returns success", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		src := &cancelingSource{inner: newMemPieces(f), cancel: cancel}
		r, _ := NewV1PieceReader(ctx, bind(t), src)
		n, err := r.Read(make([]byte, 8))
		if n != 0 || !errors.Is(err, context.Canceled) || errors.Is(err, ErrPieceUnavailable) || errors.Is(err, ErrPieceMismatch) {
			t.Fatalf("read n=%d err=%v, want 0 and context.Canceled", n, err)
		}
		if d, ok := r.Observed(); ok || r.Offset() != 0 || !errors.Is(r.Err(), context.Canceled) {
			t.Fatalf("observed=%s ok=%t offset=%d err=%v, want no digest after a canceled pass", d, ok, r.Offset(), r.Err())
		}
	})
	t.Run("source fills and its deadline passes before returning success", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		src := &cancelingSource{inner: newMemPieces(f), sleep: 60 * time.Millisecond}
		r, _ := NewV1PieceReader(ctx, bind(t), src)
		n, err := r.Read(make([]byte, 8))
		if n != 0 || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("read n=%d err=%v, want 0 and context.DeadlineExceeded", n, err)
		}
		if d, ok := r.Observed(); ok {
			t.Fatalf("digest %s observed after a deadline", d)
		}
	})
	t.Run("cancel between reads, before the last byte", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r, _ := NewV1PieceReader(ctx, bind(t), newMemPieces(f))
		if n, err := io.ReadFull(r, make([]byte, len(want)-1)); err != nil || n != len(want)-1 {
			t.Fatalf("read %d err=%v", n, err)
		}
		cancel()
		n, err := r.Read(make([]byte, 8))
		if n != 0 || !errors.Is(err, context.Canceled) {
			t.Fatalf("read n=%d err=%v, want 0 and context.Canceled with the last piece already proven in memory", n, err)
		}
		if d, ok := r.Observed(); ok || r.Offset() != int64(len(want)-1) {
			t.Fatalf("observed=%s ok=%t offset=%d, want no digest one byte short of the end", d, ok, r.Offset())
		}
	})
	t.Run("cancel after the last byte keeps the digest", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		r, _ := NewV1PieceReader(ctx, bind(t), newMemPieces(f))
		got, err := readAll(io.LimitReader(r, int64(len(want))))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("read %d err=%v", len(got), err)
		}
		cancel()
		if n, err := r.Read(make([]byte, 8)); n != 0 || err != io.EOF {
			t.Fatalf("read after the end n=%d err=%v, want 0 io.EOF (completion point passed)", n, err)
		}
		if d, ok := r.Observed(); !ok || string(d) != sha256Hex(want) {
			t.Fatalf("observed=%s ok=%t, want the oracle kept after completion", d, ok)
		}
	})
	t.Run("context already done before the first read", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		src := newMemPieces(f)
		r, _ := NewV1PieceReader(ctx, bind(t), src)
		if n, err := r.Read(make([]byte, 8)); n != 0 || !errors.Is(err, context.Canceled) || len(src.calls) != 0 {
			t.Fatalf("read n=%d err=%v calls=%v, want the cancellation with no piece requested", n, err, src.calls)
		}
	})
}

// TestReaderRefusesZeroValueBinding: a zero V1File carries no approved
// identity and no proven byte; the constructor refuses it and no reader can
// be built to observe the empty digest.
func TestReaderRefusesZeroValueBinding(t *testing.T) {
	f, _ := standard(t)
	for _, b := range []*V1File{{}, {infoHash: f.infoHash, length: 20, pieceLength: 8, total: 31, first: 0, last: 3}} {
		r, err := NewV1PieceReader(context.Background(), b, newMemPieces(f))
		if r != nil || !errors.Is(err, ErrInvalid) {
			t.Fatalf("reader=%v err=%v, want nil and ErrInvalid for %+v", r, err, b)
		}
	}
	var zero V1File
	if zero.valid() {
		t.Fatal("zero V1File reports valid")
	}
}

// ---- integration slice: raw bounds before any typed decode; pass Close ----

// TestCheckRawBoundsIsTheStructuralLimitAlone: CheckRawBounds enforces the
// byte, node and depth budgets and the canonical structure of the WHOLE
// document — the limits a typed decode of that document must not get past —
// and NOTHING of the v1 policy: a document the raw walk refuses for an info
// policy rule (the `attr` extension) passes the bounds. It is what a caller
// runs before it hands the document to another decoder.
func TestCheckRawBoundsIsTheStructuralLimitAlone(t *testing.T) {
	// A canonical document with the `attr` extension: within bounds, refused
	// by BindV1File's policy and admitted by the bounds.
	attrInfo := "d5:filesl" + "d4:attrl1:xe6:lengthi8e4:pathl1:aee" + "e4:name1:n12:piece lengthi8e" +
		"6:pieces20:" + string(mustPieceHash(t, []byte("payload00"))) + "e"
	doc := []byte("d4:info" + attrInfo + "e")
	if err := CheckRawBounds(doc); err != nil {
		t.Fatalf("a document within the bounds refused: %v", err)
	}
	if _, err := BindV1File(doc, rawHash(attrInfo), 0, 8); !errors.Is(err, ErrAdmission) {
		t.Fatalf("fixture: the policy must refuse the attr extension: %v", err)
	}
	// Byte budget, on the raw count.
	if err := CheckRawBounds(make([]byte, MaxMetainfoBytes+1)); !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), "bytes") {
		t.Fatalf("oversized: err=%v want ErrAdmission mentioning bytes", err)
	}
	// Node budget: a shallow list of empty dictionaries under one top-level
	// key — the shape that fits the byte and depth limits and used to make
	// a typed decoder materialize millions of values.
	wide := append([]byte("d7:commentl"), bytes.Repeat([]byte("de"), MaxBencodeNodes)...)
	wide = append(wide, 'e')
	if err := CheckRawBounds(wide); !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), "node budget") {
		t.Fatalf("wide: err=%v want ErrAdmission mentioning the node budget", err)
	}
	// Depth.
	deep := []byte("d7:comment" + strings.Repeat("l", maxBencodeDepth+1) + strings.Repeat("e", maxBencodeDepth+1) + "e")
	if err := CheckRawBounds(deep); !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), "nesting") {
		t.Fatalf("deep: err=%v want ErrAdmission mentioning nesting", err)
	}
	// Canonical structure: a non-canonical integer OUTSIDE the info dict.
	nonCanonical := []byte("d7:commenti05e4:info" + attrInfo + "e")
	if err := CheckRawBounds(nonCanonical); !errors.Is(err, ErrAdmission) {
		t.Fatalf("non-canonical: err=%v want ErrAdmission", err)
	}
	// Not a dictionary / trailing bytes.
	for _, bad := range [][]byte{nil, []byte("i1e"), append([]byte("d4:info"+attrInfo+"e"), 'x')} {
		if err := CheckRawBounds(bad); !errors.Is(err, ErrAdmission) {
			t.Fatalf("%q: err=%v want ErrAdmission", bad, err)
		}
	}
}

func bindFile(t *testing.T, f *v1Fixture) *V1File {
	t.Helper()
	b, err := BindV1File(f.metainfo, f.infoHash, 1, f.sizes[1])
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustPieceHash(t *testing.T, piece []byte) []byte {
	t.Helper()
	hashes, err := metainfo.GeneratePieces(bytes.NewReader(piece), int64(len(piece)), nil)
	if err != nil || len(hashes) != metainfo.HashSize {
		t.Fatalf("piece hash: %v", err)
	}
	return hashes
}

// TestReaderCloseDropsTheRestOfThePieceTheBuffersAndTheDigest: Close ends the
// pass at the reader level. Between two reads of the same piece the rest of
// the verified piece is never delivered; after the LAST byte of the file a
// digest is never observed; the piece buffers are dropped and every later
// read returns ErrPassClosed.
func TestReaderCloseDropsTheRestOfThePieceTheBuffersAndTheDigest(t *testing.T) {
	f, target := standard(t)
	pieces := newMemPieces(f)
	r, err := NewV1PieceReader(context.Background(), bindFile(t, f), pieces)
	if err != nil {
		t.Fatal(err)
	}
	// One byte of the first piece: the rest of that piece sits in `emit`.
	if n, err := r.Read(make([]byte, 1)); n != 1 || err != nil {
		t.Fatalf("first read: n=%d err=%v", n, err)
	}
	if r.bufferedBytes() == 0 {
		t.Fatal("fixture: the reader should hold its two piece buffers")
	}
	before := r.retainedBytes()
	if before != int(bindFile(t, f).ReaderFootprint()) {
		t.Fatalf("retained %d before Close, want the footprint %d (two piece buffers and the hash copy)", before, bindFile(t, f).ReaderFootprint())
	}
	r.Close()
	// Nothing of the footprint outlives Close AS THE READER'S REFERENCES: the
	// two piece buffers AND the private copy of the hash block are dropped
	// (the memory is COLLECTABLE from here, not freed — that is the GC's
	// business), so an adapter whose PieceSource retains nothing (the
	// publicationstream adapter does not) gives back a budget at Close that
	// accounts for nothing still referenced. What a RETAINING source keeps
	// (see retainingSource above) is outside Close's reach.
	if r.retainedBytes() != 0 {
		t.Fatalf("retained after Close: %d bytes (buffers %d, hashes %d)", r.retainedBytes(), r.bufferedBytes(), len(r.file.hashes))
	}
	if n, err := r.Read(make([]byte, 1)); n != 0 || !errors.Is(err, ErrPassClosed) {
		t.Fatalf("read after Close: n=%d err=%v want 0, ErrPassClosed", n, err)
	}
	if d, ok := r.Observed(); ok {
		t.Fatalf("a closed pass observed digest %q", d)
	}
	// The last piece: deliver every byte but one, then Close.
	r2, err := NewV1PieceReader(context.Background(), bindFile(t, f), pieces)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(r2, make([]byte, target-1)); err != nil {
		t.Fatal(err)
	}
	if _, ok := r2.Observed(); ok {
		t.Fatal("digest observed before the last byte")
	}
	r2.Close()
	if n, err := r2.Read(make([]byte, 1)); n != 0 || !errors.Is(err, ErrPassClosed) {
		t.Fatalf("read after Close on the last piece: n=%d err=%v", n, err)
	}
	if _, ok := r2.Observed(); ok {
		t.Fatal("digest observed after Close")
	}
	// Close is idempotent and a COMPLETED pass keeps its digest only while
	// open: Close after completion still invalidates it (documented).
	r3, err := NewV1PieceReader(context.Background(), bindFile(t, f), pieces)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(r3); err != nil {
		t.Fatal(err)
	}
	if _, ok := r3.Observed(); !ok {
		t.Fatal("fixture: the pass must complete")
	}
	r3.Close()
	if _, ok := r3.Observed(); ok {
		t.Fatal("digest observed after a completed pass was closed")
	}
}
