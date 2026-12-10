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

func TestSealRangeSealsPartialUnits(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	size := int64(2 * UnitSize)
	f, w := newContainer(t, size, scope, file)
	plain := pattern(size)

	// Sealing a range whose units were never written is refused: a hole must
	// not become "durable zeros" and later be recorded as complete data.
	if err := w.SealRange(0, UnitSize); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("seal empty range: %v, want ErrIncomplete", err)
	}
	if _, err := w.WriteAt(plain[:UnitSize], 0); err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteAt(plain[UnitSize:UnitSize+100], UnitSize); err != nil {
		t.Fatal(err)
	}
	// The boundary unit is sealed with zeros for the bytes still missing.
	if err := w.SealRange(0, UnitSize+50); err != nil {
		t.Fatalf("boundary range: %v", err)
	}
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

func TestSealRangeRefusesHoleInsideRange(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	size := int64(UnitSize)
	_, w := newContainer(t, size, scope, file)
	plain := pattern(size)
	if _, err := w.WriteAt(plain[:100], 0); err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteAt(plain[200:300], 200); err != nil {
		t.Fatal(err)
	}
	if err := w.SealRange(0, size); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("hole inside range: %v, want ErrIncomplete", err)
	}
}

func TestCloseSealsCompleteUnits(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	dir := t.TempDir()
	path := dir + "/c.bin"
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	w, err := Create(f, UnitSize, scope, file)
	if err != nil {
		t.Fatal(err)
	}
	plain := pattern(UnitSize)
	if _, err := w.WriteAt(plain, 0); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	f2, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()
	got := make([]byte, UnitSize)
	if _, err := openPlain(t, f2, scope).ReadAt(got, 0); err != nil {
		t.Fatal(err)
	}
	if string(got) != string(plain) {
		t.Fatal("Close dropped a complete unit")
	}
}

func TestBytesDurableDetectsTruncation(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	size := int64(UnitSize)
	f, w := newContainer(t, size, scope, file)
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(HeaderSize + 8); err != nil {
		t.Fatal(err)
	}
	if ok, err := w.BytesDurable(0, size); err != nil || ok {
		t.Fatalf("truncated container reported durable: ok=%v err=%v", ok, err)
	}
}

func TestWriterServesPendingBytes(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	size := int64(UnitSize)
	_, w := newContainer(t, size, scope, file)
	plain := pattern(size)
	if _, err := w.WriteAt(plain[:1000], 0); err != nil {
		t.Fatal(err)
	}
	// anacrolix reads chunks back to hash a piece before MarkComplete: written
	// bytes must be visible, and the unwritten tail must read as zeros.
	got := make([]byte, 1200)
	if _, err := w.ReadAt(got, 0); err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if string(got[:1000]) != string(plain[:1000]) {
		t.Fatal("writer did not serve pending bytes")
	}
	if !allZero(got[1000:]) {
		t.Fatal("unwritten bytes are not zero")
	}
	if _, err := w.ReadAt(make([]byte, 1), size); !errors.Is(err, io.EOF) {
		t.Fatalf("read past end: %v", err)
	}
	if _, err := w.ReadAt(make([]byte, 1), -1); !errors.Is(err, ErrBounds) {
		t.Fatalf("negative read: %v", err)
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

func TestReaderCacheSurvivesFailedOpen(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	size := int64(2 * UnitSize)
	f, w := newContainer(t, size, scope, file)
	plain := pattern(size)
	if _, err := w.WriteAt(plain, 0); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	// Damage unit 1 only: an open failure there must not poison unit 0's cache.
	// Flip the byte (XOR): writing a constant left it unchanged whenever the
	// random ciphertext already held that value (1 run in 256).
	at := UnitOffset(1, UnitSize) + NonceSize + 3
	b := make([]byte, 1)
	if _, err := f.ReadAt(b, at); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte{b[0] ^ 0xFF}, at); err != nil {
		t.Fatal(err)
	}
	r := NewReader(f, mustHeaderFromFile(t, f), mustKeyFromFile(t, f, scope))
	first := make([]byte, 16)
	if _, err := r.ReadAt(first, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadAt(make([]byte, 16), UnitSize); !errors.Is(err, ErrDamage) {
		t.Fatalf("damaged unit: %v, want ErrDamage", err)
	}
	again := make([]byte, 16)
	if _, err := r.ReadAt(again, 0); err != nil {
		t.Fatalf("re-read after damage: %v", err)
	}
	if !allZero(first) && string(again) != string(first) {
		t.Fatal("cached plaintext changed after a failed open")
	}
	if string(first) != string(plain[:16]) {
		t.Fatal("unit 0 content differs")
	}
}

func TestSealRangeSyncFailureBreaksWriter(t *testing.T) {
	key := testKey(t, 1)
	m := &memFile{}
	w, err := Create(m, UnitSize, key, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteAt(pattern(UnitSize), 0); err != nil {
		t.Fatal(err)
	}
	m.syncErr = errors.New("io error")
	if err := w.SealRange(0, UnitSize); !errors.Is(err, ErrBroken) {
		t.Fatalf("SealRange = %v, want ErrBroken", err)
	}
}
