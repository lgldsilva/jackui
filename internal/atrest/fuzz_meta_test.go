package atrest

import (
	"bytes"
	"testing"
)

// Directory markers and indexes are read from the volume, which an attacker
// with disk access controls: no input may panic, and only an authentic value
// may open.

func FuzzOpenMarker(f *testing.F) {
	scope := bytes.Repeat([]byte{4}, KeySize)
	genuine, err := SealMarker(scope, [16]byte{1}, "Movies")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(genuine)
	f.Add(genuine[:len(genuine)/2])
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, raw []byte) {
		id, name, err := OpenMarker(scope, raw)
		if err != nil {
			return
		}
		// Workers re-seal genuine with a fresh nonce: check what opened.
		if id != ([16]byte{1}) || name != "Movies" {
			t.Fatalf("forged marker opened: %x %q", id, name)
		}
	})
}

func FuzzOpenIndex(f *testing.F) {
	scope := bytes.Repeat([]byte{5}, KeySize)
	want := map[string]string{"AAAAAAAAAAAAAAAAAAAAAA": "a.mkv", "BBBBBBBBBBBBBBBBBBBBBB": "dir"}
	genuine, err := SealIndex(scope, want)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(genuine)
	f.Add(genuine[:len(genuine)-1])
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, raw []byte) {
		got, err := OpenIndex(scope, raw)
		if err != nil {
			return
		}
		if len(got) != len(want) {
			t.Fatalf("forged index opened: %v", got)
		}
		for k, v := range want {
			if got[k] != v {
				t.Fatalf("forged index opened: %v", got)
			}
		}
	})
}
