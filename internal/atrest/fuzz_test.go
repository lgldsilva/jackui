package atrest

import (
	"bytes"
	"errors"
	"io"
	"math/rand"
	"testing"
)

func FuzzParseHeader(f *testing.F) {
	h, _ := NewHeader(100, UnitSize)
	raw, _ := MarshalHeader(h, make([]byte, KeySize), make([]byte, KeySize))
	f.Add(raw)
	f.Add([]byte(nil))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = ParseHeader(data) // must never panic
	})
}

func FuzzWriterRoundTrip(f *testing.F) {
	f.Add(int64(UnitSize), int64(0), int64(UnitSize))
	f.Fuzz(func(t *testing.T, size, offset, length int64) {
		size = abs(size) % (3*UnitSize + 1)
		scope, fileKey := make([]byte, KeySize), make([]byte, KeySize)
		m := &memFile{}
		w, err := Create(m, size, scope, fileKey)
		if err != nil {
			return
		}
		plain := make([]byte, size)
		if size > 0 {
			if _, err := w.WriteAt(plain, 0); err != nil {
				return
			}
		}
		off, n := abs(offset)%(size+1), abs(length)%(size+1)
		if err := w.SealRange(off, n); err != nil && !errors.Is(err, ErrIncomplete) && !errors.Is(err, ErrBounds) {
			t.Fatalf("SealRange(%d,%d): %v", off, n, err)
		}
		got := make([]byte, size)
		if size > 0 {
			if _, err := w.ReadAt(got, 0); err != nil && !errors.Is(err, io.EOF) {
				t.Fatalf("ReadAt: %v", err)
			}
		}
		if !bytes.Equal(got, plain) {
			t.Fatalf("round trip differs for size %d", size)
		}
	})
}

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// FuzzCrashResume writes a random subset of units, abandons the writer (a
// crash), reopens the container and finishes it: the final content must match.
func FuzzCrashResume(f *testing.F) {
	f.Add(int64(2), int64(0x1234))
	f.Fuzz(func(t *testing.T, unitCount, seed int64) {
		units := abs(unitCount) % 4
		size := units * UnitSize
		scope, key := make([]byte, KeySize), make([]byte, KeySize)
		m := &memFile{}
		w, err := Create(m, size, scope, key)
		if err != nil {
			t.Fatal(err)
		}
		plain := make([]byte, size)
		rng := rand.New(rand.NewSource(abs(seed)))
		for u := int64(0); u < units; u++ {
			if rng.Intn(2) == 0 {
				continue
			}
			start := u * UnitSize
			if _, err := w.WriteAt(plain[start:start+UnitSize], start); err != nil {
				t.Fatal(err)
			}
			_ = w.SealRange(start, UnitSize)
		}
		// Crash: the writer is abandoned; no Close/Flush.
		w2, err := OpenWriter(m, scope)
		if err != nil {
			t.Fatalf("resume: %v", err)
		}
		for u := int64(0); u < units; u++ {
			start := u * UnitSize
			if _, err := w2.WriteAt(plain[start:start+UnitSize], start); err != nil {
				t.Fatal(err)
			}
		}
		if size > 0 {
			if err := w2.SealRange(0, size); err != nil {
				t.Fatalf("finish: %v", err)
			}
		}
		got := make([]byte, size)
		if size > 0 {
			if _, err := w2.ReadAt(got, 0); err != nil && !errors.Is(err, io.EOF) {
				t.Fatal(err)
			}
		}
		if !bytes.Equal(got, plain) {
			t.Fatal("crash/resume round trip differs")
		}
	})
}
