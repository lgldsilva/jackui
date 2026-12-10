package atrest

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
)

// Container constants. They are on-disk ABI: changing any of them makes every
// stored file unreadable, so they are only added to, never redefined.
const (
	// Magic starts every v1 container. Its absence is how a plaintext file is
	// told apart from an encrypted one (legacy libraries and migratable mounts).
	Magic = "JENC"
	// FormatVersion is the only version this package writes and reads.
	FormatVersion = 1
	// HeaderSize is fixed so the unit grid starts at a known offset.
	HeaderSize = 4096
	// UnitSize is the plaintext bytes sealed per unit. 16 KiB matches the
	// BitTorrent chunk size (usually 16 KiB), so a completed chunk is usually a
	// completed unit and partial units are rare; it also bounds the writer's
	// memory to one buffer per incomplete unit.
	UnitSize = 16 << 10
	// NonceSize and TagSize are AES-GCM's.
	NonceSize = 12
	TagSize   = 16
	// UnitCipherSize is a full unit on disk: nonce, ciphertext, tag.
	UnitCipherSize = UnitSize + NonceSize + TagSize
	// FileIDSize is the stable per-file identity shares bind to.
	FileIDSize = 16
	// KeySize is the AES-256 file/scope key size.
	KeySize = 32

	wrappedKeyOffset = 40
	wrappedKeySize   = KeySize + NonceSize + TagSize
	minUnitSize      = 4 << 10
	maxUnitSize      = 1 << 20
)

// Errors are checked by callers to give the operator an actionable message and
// by tests to prove the failure modes. None of them may contain key material.
var (
	// ErrNotEncrypted reports data without the v1 magic (a legacy plaintext
	// file or a file that never went through this package).
	ErrNotEncrypted = errors.New("atrest: not an encrypted container")
	// ErrVersion reports a container written by an unknown format version.
	ErrVersion = errors.New("atrest: unsupported format version")
	// ErrFormat reports a damaged or inconsistent header.
	ErrFormat = errors.New("atrest: invalid container header")
	// ErrKey reports a header that the given scope key cannot open, or a file
	// key of the wrong size.
	ErrKey = errors.New("atrest: key cannot open container")
)

// Header is the parsed fixed-size prefix of a container.
type Header struct {
	Version       uint8
	PlaintextSize int64
	FileID        [FileIDSize]byte
	UnitSize      int64
}

// gcm builds the AEAD for a 32-byte key. The error is structural (a wrong key
// length), never a property of the stored bytes.
func gcm(key []byte) (cipher.AEAD, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("%w: key must be %d bytes", ErrKey, KeySize)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrKey, err)
	}
	return cipher.NewGCM(block)
}

// maxSealPlaintext bounds one sealed blob (a data unit, a wrapped key or a
// sealed name index). Units are at most maxUnitSize; 256 MiB leaves room for a
// large name index while keeping nonce+len+tag far from int overflow.
const maxSealPlaintext = 256 << 20

// checkSealSize refuses a plaintext the sealed-buffer size can't be computed
// for safely.
func checkSealSize(n int) error {
	if n < 0 || n > maxSealPlaintext {
		return fmt.Errorf("%w: sealed blob of %d bytes exceeds %d", ErrFormat, n, maxSealPlaintext)
	}
	return nil
}

// sealWithNonce seals plaintext with a fresh random nonce and returns
// nonce||ciphertext||tag. The nonce is generated per call, never derived from
// the offset: a piece that fails its hash check is written again, and reusing a
// nonce across two different plaintexts would break GCM catastrophically.
func sealWithNonce(key, plaintext, aad []byte) ([]byte, error) {
	if err := checkSealSize(len(plaintext)); err != nil {
		return nil, err
	}
	aead, err := gcm(key)
	if err != nil {
		return nil, err
	}
	// Only the nonce is preallocated: Seal appends ciphertext and tag and grows
	// the slice itself, so no size is computed from the caller's length
	// (CodeQL go/allocation-size-overflow).
	out := make([]byte, aead.NonceSize())
	if _, err := rand.Read(out); err != nil {
		return nil, fmt.Errorf("atrest: nonce: %w", err)
	}
	return aead.Seal(out, out[:aead.NonceSize()], plaintext, aad), nil
}

// errAuthFailed marks a failed authentication tag. Wrong key and damaged bytes
// are indistinguishable inside GCM, so each caller maps it to the error its
// context can act on: ErrKey for a header, ErrDamage for sealed metadata.
var errAuthFailed = errors.New("atrest: authentication failed")

// openWithNonce reverses sealWithNonce. dst may be nil; the returned slice is
// plaintext.
func openWithNonce(key, sealed, aad []byte) ([]byte, error) {
	aead, err := gcm(key)
	if err != nil {
		return nil, err
	}
	if len(sealed) < aead.NonceSize()+aead.Overhead() {
		return nil, ErrFormat
	}
	nonce, body := sealed[:aead.NonceSize()], sealed[aead.NonceSize():]
	out, err := aead.Open(nil, nonce, body, aad)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errAuthFailed, err)
	}
	return out, nil
}

// NewFileID returns a random identity for a new container.
func NewFileID() ([FileIDSize]byte, error) {
	var id [FileIDSize]byte
	if _, err := rand.Read(id[:]); err != nil {
		return id, fmt.Errorf("atrest: file id: %w", err)
	}
	return id, nil
}

// NewKey returns a random 32-byte key (scope or file key).
func NewKey() ([]byte, error) {
	key := make([]byte, KeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("atrest: key: %w", err)
	}
	return key, nil
}

// CiphertextSize is the on-disk size of a container for the given plaintext
// size: header plus the padded unit grid. It is the size listing and free-space
// accounting must report. A non-positive unitSize falls back to UnitSize so an
// exported call cannot divide by zero.
func CiphertextSize(plaintextSize, unitSize int64) int64 {
	if unitSize <= 0 {
		unitSize = UnitSize
	}
	if plaintextSize <= 0 {
		return HeaderSize
	}
	units := (plaintextSize + unitSize - 1) / unitSize
	return HeaderSize + units*(unitSize+NonceSize+TagSize)
}

// UnitOffset is the on-disk offset of unit index.
func UnitOffset(index, unitSize int64) int64 {
	if unitSize <= 0 {
		unitSize = UnitSize
	}
	return HeaderSize + index*(unitSize+NonceSize+TagSize)
}

// UnitCount is how many units a plaintext size occupies.
func UnitCount(plaintextSize, unitSize int64) int64 {
	if unitSize <= 0 {
		unitSize = UnitSize
	}
	if plaintextSize <= 0 {
		return 0
	}
	return (plaintextSize + unitSize - 1) / unitSize
}

// NewHeader prepares a header with a fresh file identity. plaintextSize and
// unitSize are validated; a zero unitSize selects UnitSize.
func NewHeader(plaintextSize, unitSize int64) (Header, error) {
	if plaintextSize < 0 {
		return Header{}, fmt.Errorf("%w: negative plaintext size", ErrFormat)
	}
	if unitSize == 0 {
		unitSize = UnitSize
	}
	if unitSize < minUnitSize || unitSize > maxUnitSize {
		return Header{}, fmt.Errorf("%w: unit size %d out of range", ErrFormat, unitSize)
	}
	id, err := NewFileID()
	if err != nil {
		return Header{}, err
	}
	return Header{Version: FormatVersion, PlaintextSize: plaintextSize, FileID: id, UnitSize: unitSize}, nil
}

// MarshalHeader renders h and seals fileKey under the mount's wrap subkey. The
// result is exactly HeaderSize bytes, so the unit grid offset never depends on
// the header contents.
func MarshalHeader(h Header, scopeKey, fileKey []byte) ([]byte, error) {
	if len(fileKey) != KeySize {
		return nil, fmt.Errorf("%w: file key must be %d bytes", ErrKey, KeySize)
	}
	wrapKey, err := WrapKey(scopeKey)
	if err != nil {
		return nil, err
	}
	wrapped, err := sealWithNonce(wrapKey, fileKey, fileKeyAAD(h))
	if err != nil {
		return nil, err
	}
	if len(wrapped) != wrappedKeySize {
		return nil, fmt.Errorf("%w: wrapped key has %d bytes", ErrFormat, len(wrapped))
	}
	raw := make([]byte, HeaderSize)
	copy(raw, Magic)
	raw[4] = h.Version
	raw[5] = 0 // flags
	binary.BigEndian.PutUint64(raw[8:], uint64(h.PlaintextSize))
	copy(raw[16:16+FileIDSize], h.FileID[:])
	binary.BigEndian.PutUint32(raw[32:], uint32(h.UnitSize))
	copy(raw[wrappedKeyOffset:], wrapped)
	return raw, nil
}

// IsEncrypted reports whether raw starts with the v1 magic. It is the
// plaintext/container discriminator used by listings and migration.
func IsEncrypted(raw []byte) bool {
	return len(raw) >= len(Magic) && bytes.Equal(raw[:len(Magic)], []byte(Magic))
}

// ParseHeader validates and returns the header in raw.
func ParseHeader(raw []byte) (Header, error) {
	if len(raw) < HeaderSize {
		return Header{}, ErrFormat
	}
	if !IsEncrypted(raw) {
		return Header{}, ErrNotEncrypted
	}
	if raw[4] != FormatVersion {
		return Header{}, fmt.Errorf("%w: %d", ErrVersion, raw[4])
	}
	if raw[5] != 0 {
		return Header{}, fmt.Errorf("%w: unsupported flags %#x", ErrFormat, raw[5])
	}
	unitSize := int64(binary.BigEndian.Uint32(raw[32:]))
	if unitSize < minUnitSize || unitSize > maxUnitSize {
		return Header{}, fmt.Errorf("%w: unit size %d out of range", ErrFormat, unitSize)
	}
	plaintext := int64(binary.BigEndian.Uint64(raw[8:]))
	if plaintext < 0 {
		return Header{}, fmt.Errorf("%w: negative plaintext size", ErrFormat)
	}
	h := Header{
		Version:       raw[4],
		PlaintextSize: plaintext,
		UnitSize:      unitSize,
	}
	copy(h.FileID[:], raw[16:16+FileIDSize])
	return h, nil
}

// UnwrapFileKey opens the file key sealed in raw with the mount's scope key.
// A wrong key, a transplanted header or a corrupted field is ErrKey/ErrFormat;
// callers must fail closed on either.
func UnwrapFileKey(raw, scopeKey []byte) ([KeySize]byte, error) {
	var key [KeySize]byte
	h, err := ParseHeader(raw)
	if err != nil {
		return key, err
	}
	wrapped := raw[wrappedKeyOffset : wrappedKeyOffset+wrappedKeySize]
	wrapKey, err := WrapKey(scopeKey)
	if err != nil {
		return key, err
	}
	plain, err := openWithNonce(wrapKey, wrapped, fileKeyAAD(h))
	if err != nil {
		if errors.Is(err, errAuthFailed) {
			return key, ErrKey
		}
		return key, err
	}
	if len(plain) != KeySize {
		return key, ErrFormat
	}
	copy(key[:], plain)
	return key, nil
}
