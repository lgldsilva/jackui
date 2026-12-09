package atrest

import (
	"bytes"
	"errors"
	"testing"
)

func TestSealOpenUnitRoundTrip(t *testing.T) {
	key := testKey(t, 7)
	for _, n := range []int{1, 128, 4096, UnitSize} {
		plain := bytes.Repeat([]byte{byte(n)}, n)
		sealed, err := SealUnit(key, plain)
		if err != nil {
			t.Fatalf("SealUnit(%d): %v", n, err)
		}
		if len(sealed) != n+NonceSize+TagSize {
			t.Fatalf("sealed len = %d, want %d", len(sealed), n+NonceSize+TagSize)
		}
		out, err := OpenUnit(key, sealed, nil)
		if err != nil {
			t.Fatalf("OpenUnit(%d): %v", n, err)
		}
		if !bytes.Equal(out, plain) {
			t.Fatalf("plaintext differs for %d bytes", n)
		}
	}
}

func TestSealUnitUsesFreshNonce(t *testing.T) {
	key := testKey(t, 7)
	plain := make([]byte, 64)
	a, err := SealUnit(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	b, err := SealUnit(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(a, b) {
		t.Fatal("two seals of identical plaintext reused a nonce")
	}
}

func TestOpenUnitErrors(t *testing.T) {
	key := testKey(t, 7)
	plain := bytes.Repeat([]byte{1}, 64)
	sealed, _ := SealUnit(key, plain)

	damaged := append([]byte(nil), sealed...)
	damaged[len(damaged)-1] ^= 0xff
	if _, err := OpenUnit(key, damaged, nil); !errors.Is(err, ErrDamage) {
		t.Fatalf("damaged unit: err = %v, want ErrDamage", err)
	}
	if _, err := OpenUnit(testKey(t, 8), sealed, nil); !errors.Is(err, ErrDamage) {
		t.Fatalf("wrong key: err = %v, want ErrDamage", err)
	}
	if _, err := OpenUnit(key, sealed[:NonceSize+TagSize-1], nil); !errors.Is(err, ErrFormat) {
		t.Fatalf("short unit: err = %v, want ErrFormat", err)
	}
	if _, err := OpenUnit([]byte{1, 2}, sealed, nil); !errors.Is(err, ErrKey) {
		t.Fatalf("short key: err = %v, want ErrKey", err)
	}
}

func TestOpenUnitReusesDst(t *testing.T) {
	key := testKey(t, 7)
	plain := bytes.Repeat([]byte{9}, 32)
	sealed, _ := SealUnit(key, plain)
	dst := make([]byte, 0, 64)
	out, err := OpenUnit(key, sealed, dst)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, plain) {
		t.Fatal("dst reuse changed plaintext")
	}
}

func TestUnitPlainLen(t *testing.T) {
	cases := []struct {
		idx, size, unit, want int64
	}{
		{0, 0, UnitSize, 0},
		{0, 10, UnitSize, 10},
		{0, UnitSize, UnitSize, UnitSize},
		{1, UnitSize + 5, UnitSize, 5},
		{2, UnitSize + 5, UnitSize, 0},
		{-1, 100, UnitSize, 0},
	}
	for _, tc := range cases {
		if got := UnitPlainLen(tc.idx, tc.size, tc.unit); got != tc.want {
			t.Fatalf("UnitPlainLen(%d,%d,%d) = %d, want %d", tc.idx, tc.size, tc.unit, got, tc.want)
		}
	}
}

func FuzzOpenUnit(f *testing.F) {
	f.Add([]byte("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcd"))
	f.Fuzz(func(t *testing.T, data []byte) {
		key := make([]byte, KeySize)
		_, _ = OpenUnit(key, data, nil) // must never panic
	})
}
