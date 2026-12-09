package atrest

import (
	"bytes"
	"errors"
	"io"
	"math/rand"
	"os"
	"testing"
)

// newContainer creates a temp file-backed container. The file is closed by the
// test cleanup; tests reopen it to prove durability across handles.
func newContainer(t *testing.T, size int64, scope, file []byte) (*os.File, *Writer) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "container-*")
	if err != nil {
		t.Fatalf("create temp: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })
	w, err := Create(f, size, scope, file)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	return f, w
}

// openPlain opens an existing container as a plaintext ReadSeeker using the
// scope key, proving the header is self-describing (no database).
func openPlain(t *testing.T, f *os.File, scope []byte) *ReadSeeker {
	t.Helper()
	raw := make([]byte, HeaderSize)
	if _, err := f.ReadAt(raw, 0); err != nil {
		t.Fatalf("read header: %v", err)
	}
	h, err := ParseHeader(raw)
	if err != nil {
		t.Fatalf("ParseHeader: %v", err)
	}
	key, err := UnwrapFileKey(raw, scope)
	if err != nil {
		t.Fatalf("UnwrapFileKey: %v", err)
	}
	return NewReadSeeker(f, h, key, nil)
}

func pattern(size int64) []byte {
	b := make([]byte, size)
	for i := range b {
		b[i] = byte(i*31 + i/251)
	}
	return b
}

func TestWriterOutOfOrderUnitsAndChunks(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	size := int64(5*UnitSize + 1234)
	plain := pattern(size)
	f, w := newContainer(t, size, scope, file)

	units := rand.New(rand.NewSource(7)).Perm(int(UnitCount(size, UnitSize)))
	for _, u := range units {
		start := int64(u) * UnitSize
		end := start + UnitPlainLen(int64(u), size, UnitSize)
		// Write the unit in 4 KiB chunks, in a deterministic order.
		for off := start; off < end; off += 4096 {
			stop := off + 4096
			if stop > end {
				stop = end
			}
			if _, err := w.WriteAt(plain[off:stop], off); err != nil {
				t.Fatalf("WriteAt(%d): %v", off, err)
			}
		}
	}
	if err := w.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	got := make([]byte, size)
	if _, err := openPlain(t, f, scope).ReadAt(got, 0); err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("ReadAt: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatal("round trip differs")
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestWriterPartialUnitIsNotSealed(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	size := int64(2 * UnitSize)
	f, w := newContainer(t, size, scope, file)
	half := UnitSize / 2
	if _, err := w.WriteAt(pattern(int64(half)), 0); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	ct := make([]byte, UnitCipherSize)
	if _, err := f.ReadAt(ct, UnitOffset(0, UnitSize)); err != nil {
		t.Fatal(err)
	}
	if !allZero(ct) {
		t.Fatal("half-written unit reached disk")
	}
	// Completing the unit seals it with the full plaintext.
	plain := pattern(UnitSize)
	if _, err := w.WriteAt(plain[half:], int64(half)); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ReadAt(ct, UnitOffset(0, UnitSize)); err != nil {
		t.Fatal(err)
	}
	if allZero(ct) {
		t.Fatal("complete unit was not sealed")
	}
	got := make([]byte, UnitSize)
	if _, err := openPlain(t, f, scope).ReadAt(got, 0); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatal("sealed unit differs")
	}
}

func TestWriterRewriteSealedUnitKeepsRest(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	size := int64(UnitSize)
	plain := pattern(size)
	f, w := newContainer(t, size, scope, file)
	if _, err := w.WriteAt(plain, 0); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	const at, n = int64(500), int64(64)
	repl := bytes.Repeat([]byte{0xAA}, int(n))
	if _, err := w.WriteAt(repl, at); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	copy(plain[at:at+n], repl)
	got := make([]byte, size)
	if _, err := openPlain(t, f, scope).ReadAt(got, 0); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatal("rewrite did not merge with existing bytes")
	}
}

func TestWriterCloseDropsIncompleteButKeepsSealed(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	size := int64(2 * UnitSize)
	f, w := newContainer(t, size, scope, file)
	first := pattern(UnitSize)
	if _, err := w.WriteAt(first, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteAt(pattern(100), UnitSize); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	rs := openPlain(t, f, scope)
	got := make([]byte, UnitSize)
	if _, err := rs.ReadAt(got, 0); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, first) {
		t.Fatal("sealed unit lost on close")
	}
	// The incomplete unit was never durable: reading it yields the sparse zero
	// the filesystem has, not stale partial data.
	zeros := make([]byte, 100)
	if _, err := rs.ReadAt(zeros, UnitSize); err != nil {
		t.Fatal(err)
	}
	if !allZero(zeros) {
		t.Fatal("incomplete unit data leaked")
	}
}

func TestWriterBoundsAndBroken(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	size := int64(10)
	_, w := newContainer(t, size, scope, file)
	if _, err := w.WriteAt([]byte{1}, 10); !errors.Is(err, ErrBounds) {
		t.Fatalf("write at size: %v", err)
	}
	if _, err := w.WriteAt([]byte{1}, -1); !errors.Is(err, ErrBounds) {
		t.Fatalf("negative offset: %v", err)
	}
	if _, err := w.WriteAt(nil, 0); err != nil {
		t.Fatalf("empty write: %v", err)
	}
	w.broken = ErrBroken
	if _, err := w.WriteAt([]byte{1}, 0); !errors.Is(err, ErrBroken) {
		t.Fatalf("broken writer: %v", err)
	}
}

func TestFlushUnitsSealsOnlyRange(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	size := int64(3 * UnitSize)
	f, w := newContainer(t, size, scope, file)
	for i := int64(0); i < 3; i++ {
		if _, err := w.WriteAt(pattern(int64(UnitSize)), i*UnitSize); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.FlushUnits(1, 1); err != nil {
		t.Fatal(err)
	}
	ct := make([]byte, UnitCipherSize)
	for i, wantSealed := range []bool{false, true, false} {
		if _, err := f.ReadAt(ct, UnitOffset(int64(i), UnitSize)); err != nil {
			t.Fatal(err)
		}
		if sealed := !allZero(ct); sealed != wantSealed {
			t.Fatalf("unit %d sealed=%v, want %v", i, sealed, wantSealed)
		}
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ReadAt(ct, UnitOffset(0, UnitSize)); err != nil {
		t.Fatal(err)
	}
	if allZero(ct) {
		t.Fatal("Flush did not seal the remaining unit")
	}
}

func TestReaderEOFAndSparse(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	size := int64(UnitSize + 100)
	f, w := newContainer(t, size, scope, file)
	plain := pattern(int64(UnitSize))
	if _, err := w.WriteAt(plain, 0); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	rs := openPlain(t, f, scope)
	if _, err := rs.ReadAt(make([]byte, 1), size); !errors.Is(err, io.EOF) {
		t.Fatalf("read at end: %v", err)
	}
	// The last unit is sparse: zeros, not damage.
	tail := make([]byte, 100)
	if n, err := rs.ReadAt(tail, UnitSize); err != nil || n != 100 {
		t.Fatalf("sparse tail: n=%d err=%v", n, err)
	}
	if !allZero(tail) {
		t.Fatal("sparse tail is not zero")
	}
	if _, err := rs.ReadAt(make([]byte, 1), -1); !errors.Is(err, ErrBounds) {
		t.Fatalf("negative read: %v", err)
	}
	// A read crossing the end returns the bytes it produced and io.EOF.
	over := make([]byte, 200)
	if n, err := rs.ReadAt(over, size-100); n != 100 || !errors.Is(err, io.EOF) {
		t.Fatalf("cross-end read: n=%d err=%v", n, err)
	}
}

func TestReadSeeker(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	size := int64(100)
	f, w := newContainer(t, size, scope, file)
	plain := pattern(size)
	if _, err := w.WriteAt(plain, 0); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	rs := openPlain(t, f, scope)
	if got := rs.Size(); got != size {
		t.Fatalf("Size = %d, want %d", got, size)
	}
	if pos, err := rs.Seek(-10, io.SeekEnd); err != nil || pos != size-10 {
		t.Fatalf("SeekEnd: pos=%d err=%v", pos, err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(rs, buf); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf, plain[size-10:size-5]) {
		t.Fatal("read after SeekEnd differs")
	}
	if _, err := rs.Seek(-1, io.SeekStart); !errors.Is(err, ErrBounds) {
		t.Fatalf("negative seek: %v", err)
	}
	if _, err := rs.Seek(0, 42); !errors.Is(err, ErrBounds) {
		t.Fatalf("bad whence: %v", err)
	}
	if pos, err := rs.Seek(10, io.SeekStart); err != nil || pos != 10 {
		t.Fatalf("SeekStart: pos=%d err=%v", pos, err)
	}
	if pos, err := rs.Seek(5, io.SeekCurrent); err != nil || pos != 15 {
		t.Fatalf("SeekCurrent: pos=%d err=%v", pos, err)
	}
}

func TestReaderDetectsDamage(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	size := int64(UnitSize)
	f, w := newContainer(t, size, scope, file)
	if _, err := w.WriteAt(pattern(size), 0); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	at := UnitOffset(0, UnitSize) + NonceSize + 10
	if _, err := f.WriteAt([]byte{0xFF}, at); err != nil {
		t.Fatal(err)
	}
	if _, err := openPlain(t, f, scope).ReadAt(make([]byte, 16), 0); !errors.Is(err, ErrDamage) {
		t.Fatalf("damaged unit: err = %v, want ErrDamage", err)
	}
}

// TestWriterRandomizedOrders is a deterministic property test: random sizes,
// chunk sizes and write orders must always round-trip.
func TestWriterRandomizedOrders(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	rng := rand.New(rand.NewSource(42))
	for iter := 0; iter < 25; iter++ {
		size := int64(rng.Intn(int(3*UnitSize) + 17))
		plain := pattern(size)
		f, w := newContainer(t, size, scope, file)
		remaining := size
		off := int64(0)
		for remaining > 0 {
			chunk := int64(rng.Intn(9000) + 1)
			if chunk > remaining {
				chunk = remaining
			}
			if _, err := w.WriteAt(plain[off:off+chunk], off); err != nil {
				t.Fatalf("iter %d: WriteAt: %v", iter, err)
			}
			off += chunk
			remaining -= chunk
		}
		if err := w.Flush(); err != nil {
			t.Fatalf("iter %d: Flush: %v", iter, err)
		}
		got := make([]byte, size)
		if size > 0 {
			if _, err := openPlain(t, f, scope).ReadAt(got, 0); err != nil && !errors.Is(err, io.EOF) {
				t.Fatalf("iter %d: ReadAt: %v", iter, err)
			}
		}
		if !bytes.Equal(got, plain) {
			t.Fatalf("iter %d: round trip differs (size %d)", iter, size)
		}
		_ = f.Close()
	}
}
