package atrest

import (
	"errors"
	"io"
	"os"
	"testing"
)

func TestOpenWriterResume(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	size := int64(2 * UnitSize)
	dir := t.TempDir()
	path := dir + "/c.bin"
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	w, err := Create(f, size, scope, file)
	if err != nil {
		t.Fatal(err)
	}
	plain := pattern(size)
	if _, err := w.WriteAt(plain[:UnitSize], 0); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	// Resume: a fresh writer over the same file merges the second unit.
	f2, err := os.OpenFile(path, os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()
	w2, err := OpenWriter(f2, scope)
	if err != nil {
		t.Fatalf("OpenWriter: %v", err)
	}
	if w2.Header().PlaintextSize != size {
		t.Fatalf("resumed size = %d, want %d", w2.Header().PlaintextSize, size)
	}
	if _, err := w2.WriteAt(plain[UnitSize:], UnitSize); err != nil {
		t.Fatal(err)
	}
	if err := w2.Flush(); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, size)
	if _, err := openPlain(t, f2, scope).ReadAt(got, 0); err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if string(got) != string(plain) {
		t.Fatal("resume round trip differs")
	}
}

func TestOpenWriterErrors(t *testing.T) {
	scope := testKey(t, 1)
	empty, err := os.CreateTemp(t.TempDir(), "empty-*")
	if err != nil {
		t.Fatal(err)
	}
	defer empty.Close()
	if _, err := OpenWriter(empty, scope); !errors.Is(err, ErrFormat) {
		t.Fatalf("empty file: %v", err)
	}

	raw, err := MarshalHeader(mustHeader(t, 10), scope, testKey(t, 2))
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.CreateTemp(t.TempDir(), "hdr-*")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt(raw, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenWriter(f, testKey(t, 3)); !errors.Is(err, ErrKey) {
		t.Fatalf("wrong scope key: %v", err)
	}
}

func mustHeader(t *testing.T, size int64) Header {
	t.Helper()
	h, err := NewHeader(size, UnitSize)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestSealRange(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	size := int64(2 * UnitSize)
	f, w := newContainer(t, size, scope, file)
	plain := pattern(size)

	// Nothing written: a fully covered unit must refuse completion.
	if err := w.SealRange(0, UnitSize); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("empty range: %v, want ErrIncomplete", err)
	}
	// A boundary range that does not fully cover unit 1 may leave it pending.
	if _, err := w.WriteAt(plain[:UnitSize+100], 0); err != nil {
		t.Fatal(err)
	}
	if err := w.SealRange(0, UnitSize+50); err != nil {
		t.Fatalf("boundary range: %v", err)
	}
	// Once the whole range is written, sealing it succeeds.
	if _, err := w.WriteAt(plain[UnitSize+100:], UnitSize+100); err != nil {
		t.Fatal(err)
	}
	if err := w.SealRange(0, size); err != nil {
		t.Fatalf("full range: %v", err)
	}
	got := make([]byte, size)
	if _, err := openPlain(t, f, scope).ReadAt(got, 0); err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if string(got) != string(plain) {
		t.Fatal("sealed range differs")
	}
	if err := w.SealRange(-1, 1); !errors.Is(err, ErrBounds) {
		t.Fatalf("negative range: %v", err)
	}
	if err := w.SealRange(0, size+1); !errors.Is(err, ErrBounds) {
		t.Fatalf("long range: %v", err)
	}
	if err := w.SealRange(0, 0); err != nil {
		t.Fatalf("empty range length: %v", err)
	}
}

func TestSealRangeTruncatedContainerIsIncomplete(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	size := int64(UnitSize)
	f, w := newContainer(t, size, scope, file)
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(HeaderSize + 8); err != nil {
		t.Fatal(err)
	}
	if err := w.SealRange(0, size); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("truncated container: %v, want ErrIncomplete", err)
	}
}

func TestReaderInvalidate(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	size := int64(UnitSize)
	f, w := newContainer(t, size, scope, file)
	plain := pattern(size)
	if _, err := w.WriteAt(plain, 0); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	r := NewReader(f, mustHeaderFromFile(t, f), mustKeyFromFile(t, f, scope))
	first := make([]byte, 16)
	if _, err := r.ReadAt(first, 0); err != nil {
		t.Fatal(err)
	}
	r.Invalidate()
	second := make([]byte, 16)
	if _, err := r.ReadAt(second, 0); err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Fatal("invalidate changed the plaintext")
	}
}

func mustHeaderFromFile(t *testing.T, f *os.File) Header {
	t.Helper()
	raw := make([]byte, HeaderSize)
	if _, err := f.ReadAt(raw, 0); err != nil {
		t.Fatal(err)
	}
	h, err := ParseHeader(raw)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func mustKeyFromFile(t *testing.T, f *os.File, scope []byte) [KeySize]byte {
	t.Helper()
	raw := make([]byte, HeaderSize)
	if _, err := f.ReadAt(raw, 0); err != nil {
		t.Fatal(err)
	}
	key, err := UnwrapFileKey(raw, scope)
	if err != nil {
		t.Fatal(err)
	}
	return key
}
