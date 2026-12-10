package vault

import (
	"bytes"
	"testing"
)

func fuzzMaster(t testing.TB) MasterKey {
	t.Helper()
	mk, err := NewMasterKey(bytes.Repeat([]byte{7}, KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return mk
}

// No sealed value other than the genuine one opens, and nothing panics.
func FuzzOpenScopeKey(f *testing.F) {
	mk := fuzzMaster(f)
	scope := bytes.Repeat([]byte{3}, KeySize)
	genuine, err := mk.SealScopeKey("Media", scope)
	if err != nil {
		f.Fatal(err)
	}
	f.Add("Media", genuine)
	f.Add("Other", genuine)
	f.Add("Media", genuine[:len(genuine)-1])
	f.Add("", []byte{})
	f.Fuzz(func(t *testing.T, mount string, sealed []byte) {
		got, err := mk.OpenScopeKey(mount, sealed)
		if err != nil {
			return
		}
		// Fuzz workers are separate processes that re-seal genuine with a fresh
		// nonce, so the check is on what opened, not on the exact bytes.
		if mount != "Media" || !bytes.Equal(got, scope) {
			t.Fatalf("forged scope key opened: mount=%q", mount)
		}
	})
}

// A sealed scope key round-trips under its own mount name only.
func FuzzScopeKeyRoundTrip(f *testing.F) {
	mk := fuzzMaster(f)
	f.Add("Media", "Other", bytes.Repeat([]byte{1}, KeySize))
	f.Fuzz(func(t *testing.T, mount, other string, key []byte) {
		sealed, err := mk.SealScopeKey(mount, key)
		if err != nil {
			return // wrong key length is refused, not sealed
		}
		got, err := mk.OpenScopeKey(mount, sealed)
		if err != nil || !bytes.Equal(got, key) {
			t.Fatalf("round trip under %q: %v", mount, err)
		}
		if other != mount {
			if _, err := mk.OpenScopeKey(other, sealed); err == nil {
				t.Fatalf("key sealed for %q opened as %q", mount, other)
			}
		}
	})
}

// A recipient wrap opens only with the addressed identity; garbage never opens.
func FuzzUnwrapScopeKey(f *testing.F) {
	id, err := NewIdentity()
	if err != nil {
		f.Fatal(err)
	}
	scope := bytes.Repeat([]byte{5}, KeySize)
	wrapped, err := WrapForRecipient(id.Public, scope)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(wrapped)
	f.Add(wrapped[:10])
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, raw []byte) {
		got, err := id.UnwrapScopeKey(raw)
		if err != nil {
			return
		}
		if !bytes.Equal(got, scope) { // workers re-wrap: compare what opened
			t.Fatal("forged wrap opened")
		}
	})
}
