package atreststorage

import (
	"io"
	"os"

	"github.com/lgldsilva/jackui/internal/atrest"
)

// probeSegment opens path read-only (no handle lock, no cached descriptor),
// checks the container belongs to this scope and file size, and samples the
// first and last unit of [off, off+length) for ciphertext. Any failure reads
// as "not present": the piece is then re-verified or re-downloaded, never
// served from a hole.
func probeSegment(base, path string, size int64, scopeKey []byte, off, length int64) bool {
	if base != "" && rejectSymlinkedComponents(base, path) != nil {
		return false
	}
	f, err := openNoSymlink(path, os.O_RDONLY, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	raw := make([]byte, atrest.HeaderSize)
	if _, err := f.ReadAt(raw, 0); err != nil {
		return false
	}
	hdr, err := atrest.ParseHeader(raw)
	if err != nil || hdr.PlaintextSize != size {
		return false
	}
	if _, err := atrest.UnwrapFileKey(raw, scopeKey); err != nil {
		return false
	}
	if length <= 0 {
		return true
	}
	first, last := off/hdr.UnitSize, (off+length-1)/hdr.UnitSize
	return unitHasCiphertext(f, first, hdr.UnitSize) && unitHasCiphertext(f, last, hdr.UnitSize)
}

// unitHasCiphertext reads unit idx's nonce: all zeros means never sealed (a
// sparse hole), which a random nonce cannot be.
func unitHasCiphertext(ra io.ReaderAt, idx, unitSize int64) bool {
	nonce := make([]byte, atrest.NonceSize)
	if _, err := ra.ReadAt(nonce, atrest.UnitOffset(idx, unitSize)); err != nil {
		return false
	}
	for _, b := range nonce {
		if b != 0 {
			return true
		}
	}
	return false
}
