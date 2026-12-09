package atrest

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"

	"golang.org/x/crypto/hkdf"
)

// Domain-separated subkeys derived from a mount's scope key. Content, names and
// metadata never share key material, so a weakness in one layer cannot open
// another, and rotation can name exactly what it rewrites.
const (
	wrapKeyInfo = "jackui/atrest/wrap/v1"
	metaKeyInfo = "jackui/atrest/meta/v1"
	nameKeyInfo = "jackui/atrest/names/v1"
)

// deriveKey returns a 32-byte HKDF subkey of scopeKey under info.
func deriveKey(scopeKey []byte, info string) ([]byte, error) {
	if len(scopeKey) != KeySize {
		return nil, fmt.Errorf("%w: scope key must be %d bytes", ErrKey, KeySize)
	}
	key := make([]byte, KeySize)
	r := hkdf.New(sha256.New, scopeKey, nil, []byte(info))
	if _, err := r.Read(key); err != nil {
		return nil, fmt.Errorf("atrest: derive %s: %w", info, err)
	}
	return key, nil
}

// WrapKey protects file keys inside container headers.
func WrapKey(scopeKey []byte) ([]byte, error) { return deriveKey(scopeKey, wrapKeyInfo) }

// MetaKey protects directory markers, directory indexes and their keyed names.
func MetaKey(scopeKey []byte) ([]byte, error) { return deriveKey(scopeKey, metaKeyInfo) }

// NameKey derives the mount's name-protection key from the scope key.
func NameKey(scopeKey []byte) ([]byte, error) { return deriveKey(scopeKey, nameKeyInfo) }

// unitAAD binds a sealed unit to its file and index. Without it, units could be
// reordered or copied between files and still authenticate.
func unitAAD(fileID [FileIDSize]byte, index int64) []byte {
	aad := make([]byte, 0, FileIDSize+8)
	aad = append(aad, fileID[:]...)
	return binary.BigEndian.AppendUint64(aad, uint64(index))
}

// fileKeyAAD binds the sealed file key to every header field that gives it
// meaning, including the plaintext size: shrinking the size field would
// otherwise crop the file without detection.
func fileKeyAAD(h Header) []byte {
	aad := make([]byte, 0, len(Magic)+1+FileIDSize+8+8)
	aad = append(aad, Magic...)
	aad = append(aad, h.Version)
	aad = append(aad, h.FileID[:]...)
	aad = binary.BigEndian.AppendUint64(aad, uint64(h.UnitSize))
	aad = binary.BigEndian.AppendUint64(aad, uint64(h.PlaintextSize))
	return aad
}

// readFullHeader reads the fixed-size header.
func readFullHeader(r io.ReaderAt) ([]byte, error) {
	raw := make([]byte, HeaderSize)
	if _, err := r.ReadAt(raw, 0); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFormat, err)
	}
	return raw, nil
}
