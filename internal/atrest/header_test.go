package atrest

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

func testKey(t *testing.T, b byte) []byte {
	t.Helper()
	key := bytes.Repeat([]byte{b}, KeySize)
	return key
}

func TestHeaderRoundTrip(t *testing.T) {
	h, err := NewHeader(100_000, UnitSize)
	if err != nil {
		t.Fatalf("NewHeader: %v", err)
	}
	scope, file := testKey(t, 1), testKey(t, 2)
	raw, err := MarshalHeader(h, scope, file)
	if err != nil {
		t.Fatalf("MarshalHeader: %v", err)
	}
	if len(raw) != HeaderSize {
		t.Fatalf("header size = %d, want %d", len(raw), HeaderSize)
	}
	got, err := ParseHeader(raw)
	if err != nil {
		t.Fatalf("ParseHeader: %v", err)
	}
	if got.Version != FormatVersion || got.PlaintextSize != h.PlaintextSize || got.UnitSize != h.UnitSize || got.FileID != h.FileID {
		t.Fatalf("parsed header differs: %+v vs %+v", got, h)
	}
	key, err := UnwrapFileKey(raw, scope)
	if err != nil {
		t.Fatalf("UnwrapFileKey: %v", err)
	}
	if !bytes.Equal(key[:], file) {
		t.Fatal("unwrapped file key differs")
	}
}

func TestParseHeaderRejects(t *testing.T) {
	h, _ := NewHeader(10, UnitSize)
	scope, file := testKey(t, 1), testKey(t, 2)
	raw, err := MarshalHeader(h, scope, file)
	if err != nil {
		t.Fatalf("MarshalHeader: %v", err)
	}
	cases := []struct {
		name string
		raw  []byte
		want error
	}{
		{"short", raw[:10], ErrFormat},
		{"plaintext", make([]byte, HeaderSize), ErrNotEncrypted},
		{"version", mutate(raw, 4, 9), ErrVersion},
		{"flags", mutate(raw, 5, 1), ErrFormat},
		{"unit size zero", putU32(raw, 32, 0), ErrFormat},
		{"unit size huge", putU32(raw, 32, maxUnitSize*2), ErrFormat},
		{"negative size", putU64(raw, 8, ^uint64(0)), ErrFormat},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseHeader(tc.raw); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestUnwrapFileKeyFailsClosed(t *testing.T) {
	h, _ := NewHeader(10, UnitSize)
	scope, file := testKey(t, 1), testKey(t, 2)
	raw, _ := MarshalHeader(h, scope, file)

	if _, err := UnwrapFileKey(raw, testKey(t, 3)); !errors.Is(err, ErrKey) {
		t.Fatalf("wrong scope key: err = %v, want ErrKey", err)
	}
	// The file key is bound to the file identity: transplanting a header onto
	// another identity must fail even with the right scope key.
	transplanted := append([]byte(nil), raw...)
	transplanted[16] ^= 0xff
	if _, err := UnwrapFileKey(transplanted, scope); err == nil {
		t.Fatal("transplanted header accepted")
	}
	// The plaintext size is part of the AAD: cropping the field cannot silently
	// truncate the file.
	cropped := putU64(raw, 8, 1)
	if _, err := UnwrapFileKey(cropped, scope); !errors.Is(err, ErrKey) {
		t.Fatalf("cropped size: %v, want ErrKey", err)
	}
	// Corrupting the wrapped key itself is a key/format failure, never silence.
	raw[wrappedKeyOffset+5] ^= 0xff
	if _, err := UnwrapFileKey(raw, scope); !errors.Is(err, ErrKey) {
		t.Fatalf("corrupt wrapped key: err = %v, want ErrKey", err)
	}
}

func TestCiphertextSizeAndOffsets(t *testing.T) {
	unit := int64(UnitSize)
	cases := []struct {
		plain, units, size int64
	}{
		{0, 0, HeaderSize},
		{1, 1, HeaderSize + unit + NonceSize + TagSize},
		{unit, 1, HeaderSize + unit + NonceSize + TagSize},
		{unit + 1, 2, HeaderSize + 2*(unit+NonceSize+TagSize)},
	}
	for _, tc := range cases {
		if got := UnitCount(tc.plain, unit); got != tc.units {
			t.Fatalf("UnitCount(%d) = %d, want %d", tc.plain, got, tc.units)
		}
		if got := CiphertextSize(tc.plain, unit); got != tc.size {
			t.Fatalf("CiphertextSize(%d) = %d, want %d", tc.plain, got, tc.size)
		}
	}
	if got, want := UnitOffset(3, unit), int64(HeaderSize)+3*(unit+NonceSize+TagSize); got != want {
		t.Fatalf("UnitOffset(3) = %d, want %d", got, want)
	}
	if CiphertextSize(10, unit)-10 <= 0 {
		t.Fatal("container must be larger than plaintext only after the header")
	}
}

func TestHeaderAccessorsAndSizingFallbacks(t *testing.T) {
	h, _ := NewHeader(10, UnitSize)
	r := NewReader(bytes.NewReader(make([]byte, HeaderSize+UnitCipherSize)), h, [KeySize]byte{})
	if r.Header().PlaintextSize != 10 {
		t.Fatalf("reader header = %+v", r.Header())
	}
	if CiphertextSize(100, 0) != CiphertextSize(100, UnitSize) {
		t.Fatal("CiphertextSize does not fall back for a zero unit size")
	}
	if UnitOffset(2, 0) != UnitOffset(2, UnitSize) {
		t.Fatal("UnitOffset does not fall back for a zero unit size")
	}
	if UnitCount(100, 0) != UnitCount(100, UnitSize) {
		t.Fatal("UnitCount does not fall back for a zero unit size")
	}
	if _, err := MarshalHeader(h, []byte{1}, testKey(t, 1)); !errors.Is(err, ErrKey) {
		t.Fatalf("short scope key: %v", err)
	}
	if _, err := UnwrapFileKey(make([]byte, 10), testKey(t, 1)); !errors.Is(err, ErrFormat) {
		t.Fatalf("short header: %v", err)
	}
}

func TestWrapSubkeyIsNotTheScopeKey(t *testing.T) {
	h, _ := NewHeader(10, UnitSize)
	scope, fileKey := testKey(t, 1), testKey(t, 2)
	raw, err := MarshalHeader(h, scope, fileKey)
	if err != nil {
		t.Fatal(err)
	}
	// Re-seal the file key with the raw scope key: the wrap subkey split must
	// make the header unopenable.
	wrapped, err := sealWithNonce(scope, fileKey, fileKeyAAD(h))
	if err != nil {
		t.Fatal(err)
	}
	bad := append([]byte(nil), raw...)
	copy(bad[wrappedKeyOffset:], wrapped)
	if _, err := UnwrapFileKey(bad, scope); !errors.Is(err, ErrKey) {
		t.Fatalf("raw-scope-key header: %v, want ErrKey", err)
	}
	if _, err := UnwrapFileKey(raw, scope); err != nil {
		t.Fatalf("valid header: %v", err)
	}
}

func TestNewHeaderValidation(t *testing.T) {
	if _, err := NewHeader(-1, UnitSize); !errors.Is(err, ErrFormat) {
		t.Fatalf("negative size: %v", err)
	}
	if _, err := NewHeader(1, minUnitSize-1); !errors.Is(err, ErrFormat) {
		t.Fatalf("small unit: %v", err)
	}
	if _, err := NewHeader(1, maxUnitSize+1); !errors.Is(err, ErrFormat) {
		t.Fatalf("large unit: %v", err)
	}
	if _, err := NewHeader(1, 0); err != nil {
		t.Fatalf("zero unit should default: %v", err)
	}
	if _, err := MarshalHeader(Header{UnitSize: UnitSize}, testKey(t, 1), []byte{1}); !errors.Is(err, ErrKey) {
		t.Fatalf("short file key: %v", err)
	}
}

func mutate(raw []byte, off int, v byte) []byte {
	out := append([]byte(nil), raw...)
	out[off] = v
	return out
}

func putU32(raw []byte, off int, v uint32) []byte {
	out := append([]byte(nil), raw...)
	binary.BigEndian.PutUint32(out[off:], v)
	return out
}

func putU64(raw []byte, off int, v uint64) []byte {
	out := append([]byte(nil), raw...)
	binary.BigEndian.PutUint64(out[off:], v)
	return out
}

// Regression (CodeQL go/allocation-size-overflow): the sealed-buffer size is
// computed from a caller length, so an oversized plaintext must be refused
// before the allocation instead of wrapping around.
func TestSealSizeBounded(t *testing.T) {
	if err := checkSealSize(maxSealPlaintext); err != nil {
		t.Fatalf("limit itself refused: %v", err)
	}
	for _, n := range []int{maxSealPlaintext + 1, -1} {
		if err := checkSealSize(n); !errors.Is(err, ErrFormat) {
			t.Fatalf("checkSealSize(%d) = %v, want ErrFormat", n, err)
		}
	}
}
