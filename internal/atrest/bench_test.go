package atrest

import (
	"io"
	"os"
	"testing"
)

// BenchmarkSealUnit measures sealing one 16 KiB unit, the hot path of a
// download into an encrypted mount.
func BenchmarkSealUnit(b *testing.B) {
	key := make([]byte, KeySize)
	plain := make([]byte, UnitSize)
	b.SetBytes(UnitSize)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SealUnit(key, plain, nil); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkOpenUnit measures opening one sealed unit, the hot path of playback
// and of piece verification when seeding.
func BenchmarkOpenUnit(b *testing.B) {
	key := make([]byte, KeySize)
	sealed, err := SealUnit(key, make([]byte, UnitSize), nil)
	if err != nil {
		b.Fatal(err)
	}
	dst := make([]byte, 0, UnitSize)
	b.SetBytes(UnitSize)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := OpenUnit(key, sealed, dst, nil)
		if err != nil {
			b.Fatal(err)
		}
		dst = out[:0]
	}
}

// BenchmarkReaderSequential measures a sequential plaintext read over a
// multi-unit container, the pattern of direct play and HLS source reads.
func BenchmarkReaderSequential(b *testing.B) {
	const size = 8 << 20
	key := make([]byte, KeySize)
	f, err := os.CreateTemp(b.TempDir(), "bench-*")
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = f.Close() })
	w, err := Create(f, size, key, key)
	if err != nil {
		b.Fatal(err)
	}
	plain := make([]byte, size)
	if _, err := w.WriteAt(plain, 0); err != nil {
		b.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		b.Fatal(err)
	}
	raw := make([]byte, HeaderSize)
	if _, err := f.ReadAt(raw, 0); err != nil {
		b.Fatal(err)
	}
	h, err := ParseHeader(raw)
	if err != nil {
		b.Fatal(err)
	}
	fileKey, err := UnwrapFileKey(raw, key)
	if err != nil {
		b.Fatal(err)
	}
	rs := NewReadSeeker(f, h, fileKey, nil)
	buf := make([]byte, 1<<20)
	b.SetBytes(size)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := rs.Seek(0, io.SeekStart); err != nil {
			b.Fatal(err)
		}
		for off := 0; off < size; off += len(buf) {
			if _, err := io.ReadFull(rs, buf); err != nil {
				b.Fatal(err)
			}
		}
	}
}
