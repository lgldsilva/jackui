package atrest

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestDiskName(t *testing.T) {
	nameKey, err := NameKey(testKey(t, 1))
	if err != nil {
		t.Fatalf("NameKey: %v", err)
	}
	if bytes.Equal(nameKey, testKey(t, 1)) {
		t.Fatal("name key must be derived, not the scope key")
	}
	dir := [16]byte{1, 2, 3}
	other := [16]byte{1, 2, 4}

	n1 := DiskName(nameKey, dir, "Movie.mkv")
	if n1 != DiskName(nameKey, dir, "Movie.mkv") {
		t.Fatal("digest is not stable")
	}
	if len(n1) != 22 {
		t.Fatalf("digest length = %d, want 22", len(n1))
	}
	if strings.ContainsAny(n1, "/\\.") {
		t.Fatalf("digest %q is not a safe file name", n1)
	}
	if n1 == DiskName(nameKey, other, "Movie.mkv") {
		t.Fatal("same name under different parents collided")
	}
	if n1 == DiskName(nameKey, dir, "movie.mkv") {
		t.Fatal("case-only names collided")
	}
	otherKey := make([]byte, KeySize)
	n2 := DiskName(otherKey, dir, "Movie.mkv")
	if n1 == n2 {
		t.Fatal("different name keys produced the same digest")
	}
	// Long names have no special form: the digest is fixed length.
	long := strings.Repeat("a", 255)
	if got := DiskName(nameKey, dir, long); len(got) != 22 {
		t.Fatalf("long-name digest length = %d", len(got))
	}
}

func TestNameKeyDomainSeparation(t *testing.T) {
	a, err := NameKey(testKey(t, 1))
	if err != nil {
		t.Fatal(err)
	}
	b, err := NameKey(testKey(t, 1))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Fatal("NameKey is not deterministic")
	}
	// A short scope key is refused, never stretched silently.
	if _, err := NameKey([]byte{1}); err == nil {
		t.Fatal("NameKey accepted a short scope key")
	}
}

func TestMetadataRejectsShortScopeKey(t *testing.T) {
	if _, err := SealMarker([]byte{1}, [16]byte{}, "x"); err == nil {
		t.Fatal("SealMarker accepted a short scope key")
	}
	if _, _, err := OpenMarker([]byte{1}, []byte("raw")); err == nil {
		t.Fatal("OpenMarker accepted a short scope key")
	}
	if _, err := SealIndex([]byte{1}, nil); err == nil {
		t.Fatal("SealIndex accepted a short scope key")
	}
	if _, err := OpenIndex([]byte{1}, []byte("raw")); err == nil {
		t.Fatal("OpenIndex accepted a short scope key")
	}
}

func TestMarkerRoundTrip(t *testing.T) {
	scope := testKey(t, 1)
	dirID, err := NewDirID()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := SealMarker(scope, dirID, "Movies")
	if err != nil {
		t.Fatalf("SealMarker: %v", err)
	}
	if IsEncrypted(raw) {
		t.Fatal("marker must not look like a media container")
	}
	gotID, gotName, err := OpenMarker(scope, raw)
	if err != nil {
		t.Fatalf("OpenMarker: %v", err)
	}
	if gotID != dirID || gotName != "Movies" {
		t.Fatalf("marker round trip = (%x,%q), want (%x,%q)", gotID, gotName, dirID, "Movies")
	}
	if _, _, err := OpenMarker(testKey(t, 9), raw); !errors.Is(err, ErrDamage) {
		t.Fatalf("wrong key: %v", err)
	}
	raw[len(raw)-1] ^= 0xff
	if _, _, err := OpenMarker(scope, raw); !errors.Is(err, ErrDamage) {
		t.Fatalf("tampered marker: %v", err)
	}
	if _, _, err := OpenMarker(scope, []byte("short")); !errors.Is(err, ErrFormat) {
		t.Fatalf("short marker: %v", err)
	}
}

func TestIndexRoundTrip(t *testing.T) {
	scope := testKey(t, 1)
	entries := map[string]string{"abc": "Movie.mkv", "def": "Subs/"}
	raw, err := SealIndex(scope, entries)
	if err != nil {
		t.Fatalf("SealIndex: %v", err)
	}
	got, err := OpenIndex(scope, raw)
	if err != nil {
		t.Fatalf("OpenIndex: %v", err)
	}
	if len(got) != len(entries) {
		t.Fatalf("entries = %v, want %v", got, entries)
	}
	for k, v := range entries {
		if got[k] != v {
			t.Fatalf("entry %q = %q, want %q", k, got[k], v)
		}
	}
	empty, err := SealIndex(scope, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := OpenIndex(scope, empty); err != nil || len(got) != 0 {
		t.Fatalf("empty index: %v, %v", got, err)
	}
	raw[len(raw)-1] ^= 0x01
	if _, err := OpenIndex(scope, raw); !errors.Is(err, ErrDamage) {
		t.Fatalf("tampered index: %v", err)
	}
	if _, err := OpenIndex(scope, []byte("nope")); !errors.Is(err, ErrFormat) {
		t.Fatalf("short index: %v", err)
	}
}

func TestValidateName(t *testing.T) {
	for _, bad := range []string{"", ".", "..", "a/b", "a\\b", "a\x00b"} {
		if err := ValidateName(bad); !errors.Is(err, ErrName) {
			t.Fatalf("ValidateName(%q) = %v, want ErrName", bad, err)
		}
	}
	for _, ok := range []string{"Movie.mkv", "Season 1", "日本語", ".hidden"} {
		if err := ValidateName(ok); err != nil {
			t.Fatalf("ValidateName(%q) = %v", ok, err)
		}
	}
}

func TestMetadataRejectsRawScopeKeySeal(t *testing.T) {
	scope := testKey(t, 1)
	dirID := [16]byte{1}
	// A marker sealed with the raw scope key (instead of the meta subkey) must
	// not open: the subkey split is load-bearing.
	raw, err := SealMarker(scope, dirID, "Movies")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := openWithNonce(scope, raw, []byte(markerAAD))
	if err != nil {
		// Sealing happened with the meta subkey, so the raw key already fails.
		return
	}
	if _, _, err := OpenMarker(scope, sealRaw(t, scope, plain, markerAAD)); !errors.Is(err, ErrDamage) {
		t.Fatalf("raw-scope marker: %v, want ErrDamage", err)
	}
}

func sealRaw(t *testing.T, key, plain []byte, aad string) []byte {
	t.Helper()
	out, err := sealWithNonce(key, plain, []byte(aad))
	if err != nil {
		t.Fatal(err)
	}
	return out
}
