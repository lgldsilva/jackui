package atrest

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestSealRangeAndBytesDurableRejectBadBounds(t *testing.T) {
	size := int64(2 * UnitSize)
	_, w := newContainer(t, size, testKey(t, 1), testKey(t, 2))
	for _, c := range []struct{ off, length int64 }{{-1, 1}, {0, -1}, {size - 1, 5}, {size + 1, 0}} {
		if err := w.SealRange(c.off, c.length); !errors.Is(err, ErrBounds) {
			t.Errorf("SealRange(%d,%d) = %v, want ErrBounds", c.off, c.length, err)
		}
		if _, err := w.BytesDurable(c.off, c.length); !errors.Is(err, ErrBounds) {
			t.Errorf("BytesDurable(%d,%d) = %v, want ErrBounds", c.off, c.length, err)
		}
	}
	// An empty range is trivially satisfied.
	if err := w.SealRange(0, 0); err != nil {
		t.Fatalf("SealRange(0,0) = %v", err)
	}
	if ok, err := w.BytesDurable(0, 0); err != nil || !ok {
		t.Fatalf("BytesDurable(0,0) = %v, %v", ok, err)
	}
}

func TestBytesDurableFalseForPendingAndUnwrittenUnits(t *testing.T) {
	size := int64(2 * UnitSize)
	_, w := newContainer(t, size, testKey(t, 1), testKey(t, 2))
	if ok, err := w.BytesDurable(0, size); err != nil || ok {
		t.Fatalf("empty container durable = %v, %v", ok, err)
	}
	plain := pattern(size)
	if _, err := w.WriteAt(plain[:UnitSize/2], 0); err != nil {
		t.Fatal(err)
	}
	if ok, err := w.BytesDurable(0, UnitSize); err != nil || ok {
		t.Fatalf("a pending unit reported durable = %v, %v", ok, err)
	}
	if _, err := w.WriteAt(plain[UnitSize/2:UnitSize], UnitSize/2); err != nil {
		t.Fatal(err)
	}
	if err := w.SealRange(0, UnitSize); err != nil {
		t.Fatal(err)
	}
	if ok, err := w.BytesDurable(0, UnitSize); err != nil || !ok {
		t.Fatalf("sealed unit durable = %v, %v", ok, err)
	}
	if ok, err := w.BytesDurable(0, size); err != nil || ok {
		t.Fatalf("range with an unwritten unit reported durable = %v, %v", ok, err)
	}
}

func TestSealRangeRefusesNeverWrittenUnit(t *testing.T) {
	size := int64(2 * UnitSize)
	_, w := newContainer(t, size, testKey(t, 1), testKey(t, 2))
	if _, err := w.WriteAt(pattern(UnitSize), 0); err != nil {
		t.Fatal(err)
	}
	if err := w.SealRange(0, size); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("SealRange over a hole = %v, want ErrIncomplete", err)
	}
}

func TestReadAtBounds(t *testing.T) {
	size := int64(UnitSize + 100)
	_, w := newContainer(t, size, testKey(t, 1), testKey(t, 2))
	plain := pattern(size)
	if _, err := w.WriteAt(plain, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := w.ReadAt(make([]byte, 1), -1); !errors.Is(err, ErrBounds) {
		t.Fatalf("negative offset = %v", err)
	}
	if n, err := w.ReadAt(make([]byte, 4), size); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("read at EOF = %d, %v", n, err)
	}
	if n, err := w.ReadAt(nil, 10); n != 0 || err != nil {
		t.Fatalf("empty read = %d, %v", n, err)
	}
	// A read running past the end returns what exists plus io.EOF.
	got := make([]byte, 300)
	n, err := w.ReadAt(got, size-100)
	if n != 100 || !errors.Is(err, io.EOF) || !bytes.Equal(got[:n], plain[size-100:]) {
		t.Fatalf("tail read = %d, %v", n, err)
	}
	// A read spanning the unit boundary stitches both units.
	span := make([]byte, 64)
	if n, err := w.ReadAt(span, UnitSize-32); err != nil || n != 64 || !bytes.Equal(span, plain[UnitSize-32:UnitSize+32]) {
		t.Fatalf("boundary read = %d, %v", n, err)
	}
}

func TestBrokenWriterRefusesReadsAndSeals(t *testing.T) {
	key := testKey(t, 1)
	m := &memFile{syncErr: errors.New("io error")}
	w, err := Create(m, UnitSize, key, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteAt(pattern(UnitSize), 0); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); !errors.Is(err, ErrBroken) {
		t.Fatalf("Flush = %v", err)
	}
	// A broken writer must not serve bytes whose durability is unknown.
	if _, err := w.ReadAt(make([]byte, 8), 0); !errors.Is(err, ErrBroken) {
		t.Fatalf("ReadAt after break = %v, want ErrBroken", err)
	}
	if err := w.SealRange(0, UnitSize); !errors.Is(err, ErrBroken) {
		t.Fatalf("SealRange after break = %v, want ErrBroken", err)
	}
}

func TestUnreadableContainerSurfacesIOErrors(t *testing.T) {
	key := testKey(t, 1)
	m := &memFile{}
	w, err := Create(m, 2*UnitSize, key, key)
	if err != nil {
		t.Fatal(err)
	}
	// The backing store loses its tail: reads now fail with a non-EOF error,
	// which must never be mistaken for "unit never written".
	m.data = m.data[:HeaderSize]
	if err := w.SealRange(0, UnitSize); err == nil || errors.Is(err, ErrIncomplete) {
		t.Fatalf("SealRange = %v, want the I/O error", err)
	}
	if ok, err := w.BytesDurable(0, UnitSize); err == nil || ok {
		t.Fatalf("BytesDurable = %v, %v, want the I/O error", ok, err)
	}
	if _, err := w.ReadAt(make([]byte, 8), 0); err == nil || errors.Is(err, io.EOF) {
		t.Fatalf("ReadAt = %v, want the I/O error", err)
	}
	if _, err := UnitsSealed(m, w.Header()); err == nil {
		t.Fatal("UnitsSealed hid an I/O error")
	}
}

func TestReadAtFailsClosedOnDamagedSealedUnit(t *testing.T) {
	size := int64(UnitSize)
	f, w := newContainer(t, size, testKey(t, 1), testKey(t, 2))
	if _, err := w.WriteAt(pattern(size), 0); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte{0xFF}, UnitOffset(0, UnitSize)+NonceSize+9); err != nil {
		t.Fatal(err)
	}
	n, err := w.ReadAt(make([]byte, 16), 0)
	if !errors.Is(err, ErrDamage) || n != 0 {
		t.Fatalf("ReadAt over a damaged unit = %d, %v, want ErrDamage", n, err)
	}
}

func TestUnitsSealed(t *testing.T) {
	for name, check := range map[string]func(io.ReaderAt, Header) (bool, error){
		"UnitsSealed": UnitsSealed, "UnitsWritten": UnitsWritten,
	} {
		t.Run(name, func(t *testing.T) { testUnitsCheck(t, check) })
	}
	// A read error other than EOF is reported, not read as a hole.
	h, err := NewHeader(UnitSize, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := UnitsWritten(errReaderAt{}, h); err == nil {
		t.Fatal("UnitsWritten swallowed a read error")
	}
}

type errReaderAt struct{}

func (errReaderAt) ReadAt([]byte, int64) (int, error) { return 0, errors.New("io") }

func testUnitsCheck(t *testing.T, check func(io.ReaderAt, Header) (bool, error)) {
	size := int64(2*UnitSize + 10)
	f, w := newContainer(t, size, testKey(t, 1), testKey(t, 2))
	h := w.Header()
	if ok, err := check(f, h); err != nil || ok {
		t.Fatalf("fresh container = %v, %v", ok, err)
	}
	plain := pattern(size)
	// Seal units 0 and 2 only: the hole at unit 1 must not pass for data.
	if _, err := w.WriteAt(plain[:UnitSize], 0); err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteAt(plain[2*UnitSize:], 2*UnitSize); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if ok, err := check(f, h); err != nil || ok {
		t.Fatalf("container with a hole = %v, %v", ok, err)
	}
	if _, err := w.WriteAt(plain[UnitSize:2*UnitSize], UnitSize); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if ok, err := check(f, h); err != nil || !ok {
		t.Fatalf("complete container = %v, %v", ok, err)
	}
	// A container cut short is not sealed, whatever its header says.
	if err := f.Truncate(HeaderSize + 20); err != nil {
		t.Fatal(err)
	}
	if ok, err := check(f, h); err != nil || ok {
		t.Fatalf("truncated container = %v, %v", ok, err)
	}
}
