package atrest

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

// The unit-size limits are inclusive on both ends, at creation and at parse.
func TestUnitSizeLimitsAreInclusive(t *testing.T) {
	scope := bytes.Repeat([]byte{1}, KeySize)
	fileKey := bytes.Repeat([]byte{2}, KeySize)
	for _, size := range []int64{minUnitSize, maxUnitSize} {
		h, err := NewHeader(10, size)
		if err != nil {
			t.Fatalf("unit size %d refused: %v", size, err)
		}
		raw, err := MarshalHeader(h, scope, fileKey)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := ParseHeader(raw); err != nil || got.UnitSize != size {
			t.Fatalf("parse unit size %d = %+v, %v", size, got, err)
		}
	}
	for _, size := range []int64{minUnitSize - 1, maxUnitSize + 1} {
		if _, err := NewHeader(10, size); !errors.Is(err, ErrFormat) {
			t.Fatalf("unit size %d accepted: %v", size, err)
		}
	}
}

// Seeking exactly to 0 is valid from every whence; one byte before it is not.
func TestSeekToZeroIsValid(t *testing.T) {
	data := []byte("seek boundary")
	r := sealedReadSeeker(t, data)
	if _, err := r.Seek(int64(len(data)), io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if abs, err := r.Seek(-int64(len(data)), io.SeekCurrent); err != nil || abs != 0 {
		t.Fatalf("SeekCurrent to 0 = %d, %v", abs, err)
	}
	if abs, err := r.Seek(-int64(len(data)), io.SeekEnd); err != nil || abs != 0 {
		t.Fatalf("SeekEnd to 0 = %d, %v", abs, err)
	}
	if _, err := r.Seek(-1, io.SeekStart); !errors.Is(err, ErrBounds) {
		t.Fatalf("seek to -1 = %v", err)
	}
	if got, _ := io.ReadAll(r); !bytes.Equal(got, data) {
		t.Fatalf("read after seek to 0 = %q", got)
	}
}

// sealedReadSeeker seals data as a finished container and opens it.
func sealedReadSeeker(t *testing.T, data []byte) *ReadSeeker {
	t.Helper()
	scope, file := testKey(t, 1), testKey(t, 2)
	f, w := newContainer(t, int64(len(data)), scope, file)
	if _, err := w.WriteAt(data, 0); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return openPlain(t, f, scope)
}
