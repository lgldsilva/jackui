package publicationpieces

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// ---- review round 5: no retained top-level keys, bounded diagnostics,
// checker snapshot timing, timer reuse, envelope incompatibility ----

// TestWalkRetainsNoTopLevelKeys: the walk used to copy every top-level key
// name into its result before the infohash was even checked, so memory grew
// with the width of the top-level dictionary. It now keeps only the key
// COUNT and whether `piece layers` is present; the last key is a span of the
// input. 300,000 distinct keys (600k nodes, under the budget) must cost a
// few KiB, and the key count is still reported for diagnostics.
func TestWalkRetainsNoTopLevelKeys(t *testing.T) {
	info := oneFileInfo
	var top strings.Builder
	top.WriteString("d4:info")
	top.WriteString(info)
	const n = 300_000
	for i := 0; i < n; i++ {
		fmt.Fprintf(&top, "8:k%07di1e", i) // zero-padded: strictly increasing, all after "info"
	}
	top.WriteString("12:piece layersd1:a1:be") // non-empty: v2 data
	top.WriteString("e")
	doc := []byte(top.String())
	if len(doc) > MaxMetainfoBytes {
		t.Fatalf("fixture is %d bytes, above MaxMetainfoBytes", len(doc))
	}
	t.Run("walk allocation does not follow the key count", func(t *testing.T) {
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		w, err := walkMetainfo(doc)
		runtime.ReadMemStats(&after)
		if err != nil {
			t.Fatalf("walk: %v", err)
		}
		if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 32<<10 {
			t.Fatalf("walk allocated %d bytes for %d top-level keys, want at most 32 KiB: no key name may be retained", alloc, n)
		}
		if w.keyCount != n+2 || !w.has("piece layers") || w.has("announce") || w.info == nil {
			t.Fatalf("keyCount=%d pieceLayers=%t announce=%t info=%v, want %d keys counted, piece layers seen, announce absent, info kept", w.keyCount, w.has("piece layers"), w.has("announce"), w.info != nil, n+2)
		}
	})
	t.Run("bind refuses piece layers without retaining the keys", func(t *testing.T) {
		_, err, alloc := allocatedByBind(t, doc, rawHash(info), 0, 8)
		if !errors.Is(err, ErrAdmission) || !strings.Contains(err.Error(), "piece layers") {
			t.Fatalf("err=%v, want the piece layers refusal", err)
		}
		if alloc > 64<<10 {
			t.Fatalf("bind allocated %d bytes, want at most 64 KiB", alloc)
		}
	})
}

// TestRefusalDiagnosticsAreBounded: every refusal that used to copy an
// attacker-sized key, digit run or path element into its message now
// reports the offset and the length with a short sample. The allocation of
// the refusing path must not follow the size of the invalid field.
func TestRefusalDiagnosticsAreBounded(t *testing.T) {
	const big = 3 << 20
	hugeKey := strings.Repeat("x", big) // sorts after "info"
	hugeDigits := strings.Repeat("1", 2_000_000)
	tail := "4:name1:n12:piece lengthi8e6:pieces20:0123456789abcdef0123e"
	// marker locates the offending run's encoded form in the document, so the
	// expected offset is computed, not hard-coded; last takes the LAST match
	// (a duplicated key).
	type tc struct {
		name     string
		doc      string
		marker   string
		last     bool
		want     []string
		notWant  string
		maxAlloc uint64
	}
	for _, c := range []tc{
		{
			// key, value, the same key again: the third entry is unsorted.
			name: "duplicate top-level key", doc: "d4:info" + oneFileInfo + fmt.Sprint(big) + ":" + hugeKey + "i1e" + fmt.Sprint(big) + ":" + hugeKey + "i1ee",
			marker: fmt.Sprint(big) + ":", last: true,
			want: []string{"duplicated or unsorted", "3145728 bytes at offset"}, notWant: strings.Repeat("x", 64), maxAlloc: 64 << 10,
		},
		{
			name: "integer too large", doc: "d4:infod6:lengthi8e4:name5:a.bin12:piece lengthi" + hugeDigits + "e6:pieces20:0123456789abcdef0123ee",
			marker: hugeDigits,
			want:   []string{"does not fit in int64", "2000000 digits at offset"}, notWant: strings.Repeat("1", 64), maxAlloc: 64 << 10,
		},
		{
			name: "string length too large", doc: "d4:infod6:lengthi8e4:name" + hugeDigits + ":x12:piece lengthi8e6:pieces20:0123456789abcdef0123ee",
			marker: hugeDigits,
			want:   []string{"string length", "2000000 digits at offset"}, notWant: strings.Repeat("1", 64), maxAlloc: 64 << 10,
		},
		{
			// `zzz…` sorts after every pure v1 key, so the closed-set check is what refuses.
			name: "unknown info key", doc: "d4:info" + strings.TrimSuffix(oneFileInfo, "e") + fmt.Sprint(big) + ":" + strings.Repeat("z", big) + "i1ee",
			marker: fmt.Sprint(big) + ":",
			want:   []string{"not part of a pure v1 info dict", "3145728 bytes at offset"}, notWant: strings.Repeat("z", 64), maxAlloc: 64 << 10,
		},
		{
			name: "invalid path element", doc: "d4:infod5:filesld6:lengthi8e4:pathl" + fmt.Sprint(big) + ":x/" + strings.Repeat("b", big-2) + "eee" + tail + "e",
			marker: fmt.Sprint(big) + ":",
			want:   []string{"invalid element", "3145728 bytes at offset"}, notWant: strings.Repeat("b", 64), maxAlloc: 64 << 10,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := []byte(c.doc)
			if len(doc) > MaxMetainfoBytes {
				t.Fatalf("fixture is %d bytes, above MaxMetainfoBytes", len(doc))
			}
			b, err, alloc := allocatedByBind(t, doc, rawHash(oneFileInfo), 0, 8)
			if b != nil || !errors.Is(err, ErrAdmission) {
				t.Fatalf("b=%+v err=%v, want an ErrAdmission refusal", b, err)
			}
			if alloc > c.maxAlloc {
				t.Fatalf("refusal allocated %d bytes, above %d: the diagnostic must not copy the invalid field", alloc, c.maxAlloc)
			}
			runAt := strings.Index(c.doc, c.marker)
			if c.last {
				runAt = strings.LastIndex(c.doc, c.marker)
			}
			if runAt < 0 {
				t.Fatal("marker missing from the fixture")
			}
			for _, w := range append(c.want, fmt.Sprintf("offset %d", runAt)) {
				if !strings.Contains(err.Error(), w) {
					t.Fatalf("err=%q does not report %q (run at %d)", err, w, runAt)
				}
			}
			if strings.Contains(err.Error(), c.notWant) {
				t.Fatalf("err=%q carries a %d-byte run of the invalid field", err, len(c.notWant))
			}
			if len(err.Error()) > 512 {
				t.Fatalf("err=%q is %d bytes long, want a bounded diagnostic", err, len(err.Error()))
			}
		})
	}
}

// firstBufferSource keeps the buffer of the first call of every piece and
// modifies it during the SECOND call (synchronously, which PieceSource
// allows: a buffer may be written inside a later call) or, for the late
// variant, only after the second call returned (injected through the settle
// hook, which is a write outside any call).
type firstBufferSource struct {
	inner *memPieces
	late  bool
	first map[int][]byte
	seen  map[int]int
}

func (s *firstBufferSource) ReadPiece(ctx context.Context, index int, buf []byte) error {
	if err := s.inner.ReadPiece(ctx, index, buf); err != nil {
		return err
	}
	if s.seen == nil {
		s.seen, s.first = map[int]int{}, map[int][]byte{}
	}
	s.seen[index]++
	if s.seen[index] == 1 {
		s.first[index] = buf
		return nil
	}
	if !s.late {
		s.first[index][0] ^= 0xff // inside the second call: allowed
	}
	return nil
}

// TestContractCheckerAllowsASynchronousWriteToTheFirstBufferDuringTheSecondCall:
// the PieceSource contract forbids writes outside a call, not inside a later
// one. A source that scribbles on the buffer of the first call while the
// second call runs must pass; the same write after the second call returned
// must be reported.
func TestContractCheckerAllowsASynchronousWriteToTheFirstBufferDuringTheSecondCall(t *testing.T) {
	f, target := standard(t)
	b, _ := BindV1File(f.metainfo, f.infoHash, target, f.sizes[target])
	sync := &firstBufferSource{inner: newMemPieces(f)}
	if err := VerifyPieceSourceContract(context.Background(), sync, b); err != nil {
		t.Fatalf("synchronous write to the first buffer inside the second call refused: %v", err)
	}
	for _, c := range []struct {
		name  string
		piece int
	}{{"first piece", 0}, {"last piece", 3}} {
		t.Run("late write on the first buffer after the second call: "+c.name, func(t *testing.T) {
			late := &firstBufferSource{inner: newMemPieces(f), late: true}
			old := contractSettleHook
			contractSettleHook = func(piece, call int) {
				if piece == c.piece && call == 2 {
					late.first[piece][len(late.first[piece])-1] ^= 0xff
				}
			}
			defer func() { contractSettleHook = old }()
			err := VerifyPieceSourceContract(context.Background(), late, b)
			if err == nil || !strings.Contains(err.Error(), "after ReadPiece returned") || !strings.Contains(err.Error(), fmt.Sprintf("piece %d", c.piece)) {
				t.Fatalf("err=%v, want the late write on piece %d reported", err, c.piece)
			}
		})
	}
}

// quietSource is a PieceSource that allocates nothing per call, so a
// measurement around the checker sees only the checker's own allocation.
type quietSource struct{ f *v1Fixture }

func (q quietSource) ReadPiece(ctx context.Context, index int, buf []byte) error {
	n := q.f.pieceLen(index)
	copy(buf, q.f.data[int64(index)*q.f.pieceLength:int64(index)*q.f.pieceLength+n])
	return nil
}

// TestContractCheckerWindowStartsAtTheSnapshot: the window of a call
// opens at the snapshot the checker takes the moment ReadPiece returned —
// the first thing it does afterwards — and its comparison is between that
// snapshot and the buffer at the end of the window. A write injected inside
// the window — where the hook runs: after the snapshot and, on the second
// call, after the content comparison of the second buffer — is reported,
// on the second call of the last piece included; a write undone inside the
// window is not, because the comparison is between snapshots, not a trace
// of writes. This test does not exercise the interval between ReadPiece
// returning and the snapshot. The checker does not
// promise to see every write; see its doc.
//
// The two runs differ ONLY in whether the hook undoes its write, so the
// second one proves the limit only if the write really landed on the
// buffer of THAT run: each run checks a fresh source (a reused one keeps
// the buffer of the previous run, since its per-piece call counters have
// moved past 2, and the hook would then scribble on a buffer nobody reads
// any more), the hook scribbles only in the window of the last piece's
// second call, and every run asserts that the hook fired there exactly
// once, on the buffer that call filled in this run (seen[last] == 2), and
// that the scribble changed it. Remove the restoration and the second run
// fails like the first.
func TestContractCheckerWindowStartsAtTheSnapshot(t *testing.T) {
	f, target := standard(t)
	b, _ := BindV1File(f.metainfo, f.infoHash, target, f.sizes[target])
	last := b.last
	type observed struct {
		fired    int  // hook invocations in the window of last/2, the checker's last window
		changed  bool // the scribble altered the buffer of last/2 in this run
		restored bool // the buffer equalled its pre-scribble content when the hook returned
		err      error
	}
	// run checks a FRESH arming source; the hook writes only in the window
	// of the last piece's second call (the last window of the check), on the
	// buffer that call filled.
	run := func(restore bool) observed {
		late := &lateWriteSource{inner: newMemPieces(f), onCall: 2, onPiece: last}
		var o observed
		old := contractSettleHook
		contractSettleHook = func(piece, call int) {
			if piece != last || call != 2 {
				return
			}
			o.fired++
			if late.seen[last] != 2 || len(late.last) != int(b.pieceLen(last)) {
				t.Fatalf("hook at %d/2 holds a buffer not filled by this run's call (seen=%d len=%d), so the write would land on a stale buffer", last, late.seen[last], len(late.last))
			}
			before := append([]byte(nil), late.last...)
			late.scribble()
			o.changed = !bytes.Equal(late.last, before)
			if restore {
				copy(late.last, before)
			}
			o.restored = bytes.Equal(late.last, before)
		}
		defer func() { contractSettleHook = old }()
		o.err = VerifyPieceSourceContract(context.Background(), late, b)
		if o.fired != 1 {
			t.Fatalf("hook fired %d times in the window of piece %d call 2, want exactly once: the last window follows the second call of the last piece", o.fired, last)
		}
		if !o.changed {
			t.Fatal("the scribble did not change the buffer: the run would prove nothing about the restoration")
		}
		return o
	}
	reported := func(err error) bool {
		return err != nil && strings.Contains(err.Error(), "after ReadPiece returned") && strings.Contains(err.Error(), fmt.Sprintf("piece %d", last))
	}
	kept := run(false)
	if kept.restored || !reported(kept.err) {
		t.Fatalf("err=%v restored=%t, want the write injected inside the last window (after its snapshot and the content comparison) reported", kept.err, kept.restored)
	}
	undone := run(true)
	if !undone.restored || undone.err != nil {
		t.Fatalf("err=%v restored=%t, want a write undone inside the window to be invisible to the snapshot comparison (the documented limit)", undone.err, undone.restored)
	}
}

// allocOf runs f once and returns the bytes it allocated in total.
func allocOf(f func()) uint64 {
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// TestContractCheckerAllocatesNothingPerWindow: the checker's allocations
// are two, as its doc states — one timer per check and one piece hash per
// piece (measured here, about 360 bytes) — and nothing per settle window:
// the windows reuse one time.Timer instead of time.After's timer per window
// (about 300 bytes each, measured). With a source that allocates nothing
// the whole check must stay within exactly that budget.
func TestContractCheckerAllocatesNothingPerWindow(t *testing.T) {
	f, target := standard(t)
	b, _ := BindV1File(f.metainfo, f.infoHash, target, f.sizes[target])
	first, last := b.PieceRange()
	pieces := last - first + 1
	src := quietSource{f}
	if err := VerifyPieceSourceContract(context.Background(), src, b); err != nil {
		t.Fatal(err)
	}
	piece := make([]byte, 8)
	copy(piece, f.data[:8])
	hashCost := allocOf(func() {
		for i := 0; i < 64; i++ {
			hashPiece(piece)
		}
	}) / 64
	const (
		perWindow    = 64  // bytes a window may still cost (the hook, the select)
		oneTimeAllow = 512 // the timer and the deferred stop
	)
	for run := 0; run < 2; run++ {
		alloc := allocOf(func() {
			if err := VerifyPieceSourceContract(context.Background(), src, b); err != nil {
				t.Fatal(err)
			}
		})
		if want := uint64(oneTimeAllow) + uint64(pieces)*(hashCost+2*perWindow); alloc > want {
			t.Fatalf("check allocated %d bytes for %d pieces (%d windows), above %d (hash %d/piece + %d/window + %d once): the windows must reuse one timer", alloc, pieces, 2*pieces, want, hashCost, perWindow, oneTimeAllow)
		}
	}
}
