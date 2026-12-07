package publicationpieces

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

// ---- review round 4: typed decode of the validated info only, files limit
// during the walk, allocation bounds over the whole bind path, contract
// checker buffers and settle windows ----

// oneFileInfo is a well-formed single-file info dict over 8 bytes with one
// 8-byte piece; every case binds under the infohash of ITS OWN info bytes.
const oneFileInfo = "d6:lengthi8e4:name5:a.bin12:piece lengthi8e6:pieces20:0123456789abcdef0123e"

func infoTail(pieces string) string { return "4:name1:n12:piece lengthi8e" + pieces }

// TestBindDecodesOnlyTheInfoDict: the typed cross-check runs over the raw,
// validated info bytes alone. A top-level field this package never reads is
// neither typed-checked nor materialized: `announce` as an integer makes
// the library's metainfo.Load refuse the whole document, yet the info dict
// is pure v1 and binds. The top-level rules that remain (canonical
// dictionary consuming the whole input, no `piece layers`, an `info` key
// holding a dictionary) are exercised by TestBindRefusesAmbiguousRawStructure
// and TestBindRefusesBeforeAnyIO.
func TestBindDecodesOnlyTheInfoDict(t *testing.T) {
	doc := []byte("d8:announcei5e4:info" + oneFileInfo + "e")
	hash := rawHash(oneFileInfo)
	if _, err := metainfo.Load(bytes.NewReader(doc)); err == nil {
		t.Fatal("fixture must be a document the library's typed decode of the whole document refuses")
	}
	b, err := BindV1File(doc, hash, 0, 8)
	if err != nil || b == nil || b.InfoHash() != hash || b.Length() != 8 {
		t.Fatalf("err=%v b=%+v, want the pure v1 info bound by its raw hash: the top-level field is not part of the identity", err, b)
	}
	// The identity still covers the info dict only: the same info under
	// another approved hash is refused.
	mustRefuseAdmission(t, doc, rawHash(strings.Replace(oneFileInfo, "i8e4:name", "i9e4:name", 1)), 0, 8)
}

// allocatedBy BindV1File returns the bytes the call allocated in total
// (cumulative, not peak: every byte the bind path allocated, collected or
// not). The bencode package caches struct layouts on first use, so a tiny
// document is bound once before measuring.
func allocatedByBind(t *testing.T, doc []byte, hash metainfo.Hash, index int, size int64) (b *V1File, err error, allocated uint64) {
	t.Helper()
	if _, err := BindV1File([]byte("d4:info"+oneFileInfo+"e"), rawHash(oneFileInfo), 0, 8); err != nil {
		t.Fatalf("warm-up bind: %v", err)
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	b, err = BindV1File(doc, hash, index, size)
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(b)
	return b, err, after.TotalAlloc - before.TotalAlloc
}

// TestBindAllocationIsBoundedIncludingIgnoredFields: memory over the WHOLE
// bind path (raw walk, typed cross-check, geometry) does not follow what an
// adversary puts into fields this package does not read. Each case stays
// under MaxMetainfoBytes and the node budget where stated, so only the
// memory bound can refuse or admit it. Bounds are in bytes with a wide
// margin over the measured value (documented per case); a regression that
// materializes skipped values, walks past the files limit or decodes the
// whole document typewise overshoots by tens of MiB.
func TestBindAllocationIsBoundedIncludingIgnoredFields(t *testing.T) {
	const mib = 1 << 20
	tail := infoTail("6:pieces20:0123456789abcdef0123e")
	cases := []struct {
		name      string
		info      string
		topExtra  string
		index     int
		size      int64
		wantBound bool
		wantErr   string // substring of the refusal, when not bound
		maxAlloc  uint64
	}{
		{
			// 1,000,000 integers under an unused top-level key: 3 MB, 1M
			// nodes under MaxBencodeNodes, valid bencode. Skipped by the raw
			// walk and never seen by the typed decode. Measured: < 64 KiB.
			name: "unused top-level list of one million integers", info: oneFileInfo,
			topExtra: "1:xl" + strings.Repeat("i1e", 1_000_000) + "e",
			index:    0, size: 8, wantBound: true, maxAlloc: 1 * mib,
		},
		{
			// 300,000 well-formed file entries: 7.5 MB, 1.2M nodes (ABOVE the
			// node budget) and 4.6× the files limit. The files limit must
			// refuse during the walk, before the node budget, so the refusal
			// names `files` and only the lengths parsed so far were kept
			// (512 KB of int64, grown by doubling).
			name: "files list above both the files and the node limits", info: "d5:filesl" + strings.Repeat("d6:lengthi1e4:pathl1:aee", 300_000) + "e" + tail,
			index: 0, size: 1, wantErr: "files", maxAlloc: 4 * mib,
		},
		{
			// A single file whose path holds 500,000 elements: valid
			// elements, far above MaxPathElements. Each element would be a
			// materialized string in the typed cross-check; the budget
			// refuses it during the walk. Measured: < 64 KiB.
			name: "path far above the path element budget", info: "d5:filesld6:lengthi8e4:pathl" + strings.Repeat("1:a", 500_000) + "eee" + tail,
			index: 0, size: 8, wantErr: "path elements", maxAlloc: 1 * mib,
		},
		{
			// A file entry that is not a dictionary, placed after 60,000
			// well-formed entries (under the files limit): refused at that
			// entry; the lengths kept so far are 480 KB of int64, grown by
			// doubling. Measured: ~1.5 MiB.
			name: "invalid file entry after sixty thousand valid ones", info: "d5:filesl" + strings.Repeat("d6:lengthi1e4:pathl1:aee", 60_000) + "i0ee" + tail,
			index: 0, size: 1, wantErr: "file 60000 is not a dictionary", maxAlloc: 4 * mib,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			doc := []byte("d4:info" + c.info + c.topExtra + "e")
			if len(doc) > MaxMetainfoBytes {
				t.Fatalf("fixture is %d bytes, above MaxMetainfoBytes: the byte limit must not be what refuses it", len(doc))
			}
			b, err, alloc := allocatedByBind(t, doc, rawHash(c.info), c.index, c.size)
			if alloc > c.maxAlloc {
				t.Fatalf("bind allocated %d bytes, above the bound of %d (err=%v)", alloc, c.maxAlloc, err)
			}
			t.Logf("allocated %d bytes", alloc)
			if c.wantBound {
				if err != nil || b == nil {
					t.Fatalf("err=%v, want the document bound", err)
				}
				return
			}
			if err == nil || b != nil || !errors.Is(err, ErrAdmission) {
				t.Fatalf("b=%+v err=%v, want an ErrAdmission refusal", b, err)
			}
			if !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("err=%q does not name %q", err, c.wantErr)
			}
			if strings.Contains(err.Error(), "node budget") {
				t.Fatalf("err=%q: the node budget must not be the rule refusing this document", err)
			}
		})
	}
}

// TestBindTypedPathAllocationAtTheFilesLimit: the typed cross-check over an
// admitted info dict at the files limit (65,536 one-byte files) is the
// largest materialization the bind path performs: the library's own
// []FileInfo, one entry per file, discarded once the facts are compared.
// Its cost is bounded by MaxFiles and NOT by the document's node count or
// path elements (MaxPathElements), and is measured here so a change that
// makes it grow per node — e.g. decoding the whole document again — is
// caught. The library's reflect-based decoder costs about 1.2 KB
// cumulatively per file (slice growth): 83 MiB measured on go1.27; the
// bound leaves margin for another toolchain. Lowering MaxFiles is the knob
// that scales this worst case.
func TestBindTypedPathAllocationAtTheFilesLimit(t *testing.T) {
	entry := "d6:lengthi1e4:pathl1:aee"
	// 65,536 one-byte files: 8,192 pieces of 8 bytes.
	info := "d5:filesl" + strings.Repeat(entry, MaxFiles) + "e4:name1:n12:piece lengthi8e6:pieces" + fmt.Sprint(20*8192) + ":" + strings.Repeat("x", 20*8192) + "e"
	doc := []byte("d4:info" + info + "e")
	if len(doc) > MaxMetainfoBytes {
		t.Fatalf("fixture is %d bytes, above MaxMetainfoBytes", len(doc))
	}
	// The LAST file (one byte at offset 65,535) intersects the last piece only.
	b, err, alloc := allocatedByBind(t, doc, rawHash(info), MaxFiles-1, 1)
	if err != nil || b == nil || b.Length() != 1 || b.Offset() != MaxFiles-1 {
		t.Fatalf("err=%v b=%+v, want the torrent at the files limit bound", err, b)
	}
	if first, last := b.PieceRange(); first != 8191 || last != 8191 {
		t.Fatalf("piece range [%d,%d], want the last of 8,192 pieces of 8 bytes", first, last)
	}
	const maxAlloc = 128 << 20
	if alloc > maxAlloc {
		t.Fatalf("bind at the files limit allocated %d bytes, above the bound of %d", alloc, maxAlloc)
	}
	t.Logf("allocated %d bytes", alloc)
}

// TestBindRefusesPathElementBudgetDuringTheWalk: MaxPathElements bounds the
// total number of path elements (`path` and `path.utf-8` together) of the
// info dict; a document at the budget is admitted and one element more is
// refused, naming the budget.
func TestBindRefusesPathElementBudgetDuringTheWalk(t *testing.T) {
	tail := infoTail("6:pieces20:0123456789abcdef0123e")
	if MaxPathElements%2 != 0 {
		t.Fatal("fixture splits the budget over path and path.utf-8")
	}
	// One file with MaxPathElements/2 elements in each of its two path keys.
	elem := strings.Repeat("1:a", MaxPathElements/2)
	at := "d5:filesld6:lengthi8e4:pathl" + elem + "e10:path.utf-8l" + elem + "eee" + tail
	if b, err := BindV1File([]byte("d4:info"+at+"e"), rawHash(at), 0, 8); err != nil || b == nil {
		t.Fatalf("document at the path element budget: err=%v b=%+v, want admitted", err, b)
	}
	over := "d5:filesld6:lengthi8e4:pathl" + elem + "1:be10:path.utf-8l" + elem + "eee" + tail
	_, err := BindV1File([]byte("d4:info"+over+"e"), rawHash(over), 0, 8)
	if !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), "path elements") {
		t.Fatalf("err=%v, want the path element budget to refuse", err)
	}
}

// zeroFixture is a v1 torrent whose content is entirely zero bytes: every
// piece hashes like a buffer nobody wrote to.
func zeroFixture(t *testing.T, pieceLength int64, sizes ...int64) *v1Fixture {
	t.Helper()
	var total int64
	for _, s := range sizes {
		total += s
	}
	info := &metainfo.Info{Name: "zeros", PieceLength: pieceLength}
	var off int64
	for i, s := range sizes {
		info.Files = append(info.Files, metainfo.FileInfo{Length: s, Path: []string{"f", fmt.Sprint(i)}})
		off += s
	}
	data := make([]byte, total)
	if err := info.GeneratePieces(func(fi metainfo.FileInfo) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(data[fi.TorrentOffset : fi.TorrentOffset+fi.Length])), nil
	}); err != nil {
		t.Fatal(err)
	}
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: infoBytes}
	miBytes, err := bencode.Marshal(mi)
	if err != nil {
		t.Fatal(err)
	}
	return &v1Fixture{data: data, sizes: sizes, pieceLength: pieceLength, total: total, info: info, metainfo: miBytes, infoHash: mi.HashInfoBytes()}
}

// TestContractCheckerRefusesASourceThatWritesNothingEvenForAZeroPiece: the
// checker hands the source buffers that are NOT zero-initialized, so a
// source that returns nil without writing a byte is refused by content even
// when the piece's true bytes are all zeros — which a zero-filled buffer
// would reproduce exactly. A source that writes the first call and nothing
// on the second is refused by the second call's content comparison.
func TestContractCheckerRefusesASourceThatWritesNothingEvenForAZeroPiece(t *testing.T) {
	f := zeroFixture(t, 8, 8, 16)
	b, err := BindV1File(f.metainfo, f.infoHash, 1, 16)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyPieceSourceContract(context.Background(), newMemPieces(f), b); err != nil {
		t.Fatalf("well-behaved source over zero pieces refused: %v", err)
	}
	silent := newMemPieces(f)
	silent.fill = false
	err = VerifyPieceSourceContract(context.Background(), silent, b)
	if !errors.Is(err, ErrPieceMismatch) || !strings.Contains(err.Error(), "piece 1 (contract") {
		t.Fatalf("err=%v, want piece 1 (all zeros) refused by hash: the buffer must not start zeroed", err)
	}
	second := newMemPieces(f)
	second.onCall = func(index, call int, buf []byte) bool { return call == 2 }
	err = VerifyPieceSourceContract(context.Background(), second, b)
	if err == nil || !strings.Contains(err.Error(), "second call") {
		t.Fatalf("err=%v, want the unwritten second call refused by content, not by a zero buffer matching zero bytes", err)
	}
}

// TestContractCheckerWatchesEveryCallIncludingTheLastPiece: the settle
// window follows EVERY call, not only the first of a piece: a write after
// the second call returned is reported for the first piece and for the last
// piece of the range alike (the old checker stopped watching after the
// second call's content comparison and never settled the last piece).
func TestContractCheckerWatchesEveryCallIncludingTheLastPiece(t *testing.T) {
	f, target := standard(t)
	b, _ := BindV1File(f.metainfo, f.infoHash, target, f.sizes[target])
	first, last := b.PieceRange()
	for _, c := range []struct {
		name  string
		piece int
		call  int
	}{
		{"after the first call of the first piece", first, 1},
		{"after the second call of the first piece", first, 2},
		{"after the second call of the last piece", last, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			late := &lateWriteSource{inner: newMemPieces(f), onCall: c.call, onPiece: c.piece}
			var windows []string
			old := contractSettleHook
			contractSettleHook = func(piece, call int) {
				windows = append(windows, fmt.Sprintf("%d/%d", piece, call))
				late.scribble()
			}
			defer func() { contractSettleHook = old }()
			err := VerifyPieceSourceContract(context.Background(), late, b)
			if err == nil || !strings.Contains(err.Error(), "after ReadPiece returned") || !strings.Contains(err.Error(), fmt.Sprintf("piece %d", c.piece)) {
				t.Fatalf("err=%v, want the late write on piece %d call %d reported", err, c.piece, c.call)
			}
			want := fmt.Sprintf("%d/%d", c.piece, c.call)
			if len(windows) == 0 || windows[len(windows)-1] != want {
				t.Fatalf("settle windows %v, want the last one to be %s: every call is settled, the last piece's second call included", windows, want)
			}
		})
	}
}

// TestContractCheckerCostIsDocumentedAndBoundedByTheContext: the checker
// waits two settle windows per piece of the range and observes the context
// between calls, so a context with a deadline ends it; it cannot interrupt a
// ReadPiece that blocks while ignoring the context.
func TestContractCheckerCostIsBoundedByTheContext(t *testing.T) {
	f, target := standard(t)
	b, _ := BindV1File(f.metainfo, f.infoHash, target, f.sizes[target])
	first, last := b.PieceRange()
	pieces := last - first + 1
	started := time.Now()
	if err := VerifyPieceSourceContract(context.Background(), newMemPieces(f), b); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(started); took < 2*time.Duration(pieces)*contractSettle {
		t.Fatalf("checker took %v, want at least two settle windows (%v) per piece", took, 2*time.Duration(pieces)*contractSettle)
	}
	ctx, cancel := context.WithTimeout(context.Background(), contractSettle)
	defer cancel()
	counting := newMemPieces(f)
	if err := VerifyPieceSourceContract(ctx, counting, b); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v, want the deadline to end the check", err)
	}
	if len(counting.calls) > 2 {
		t.Fatalf("%d ReadPiece calls, want the check stopped within the first piece's windows", len(counting.calls))
	}
}
