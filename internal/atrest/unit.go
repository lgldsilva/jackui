package atrest

import (
	"crypto/cipher"
	"errors"
	"fmt"
)

// ErrDamage reports a unit (or header) whose authentication tag failed: the
// bytes were changed after they were written, or the mount returned garbage.
// It is deliberately distinct from ErrKey so an operator can tell "wrong key"
// from "damaged data".
var ErrDamage = errors.New("atrest: integrity check failed")

// SealUnit seals one unit's plaintext with a fresh random nonce. aad must bind
// the unit to its file and index (see unitAAD), so rearranged or transplanted
// units fail to open. The returned slice is nonce||ciphertext||tag.
func SealUnit(key, plaintext, aad []byte) ([]byte, error) {
	return sealWithNonce(key, plaintext, aad)
}

// OpenUnit decrypts one unit into dst (allocated when nil or too small).
// A tag failure is ErrDamage.
func OpenUnit(key, sealed, dst, aad []byte) ([]byte, error) {
	aead, err := gcm(key)
	if err != nil {
		return nil, err
	}
	if len(sealed) < aead.NonceSize()+aead.Overhead() {
		return nil, ErrFormat
	}
	plainLen := len(sealed) - aead.NonceSize() - aead.Overhead()
	if cap(dst) >= plainLen {
		dst = dst[:plainLen]
	} else {
		dst = make([]byte, plainLen)
	}
	return openUnitInto(aead, sealed, dst, aad)
}

// openUnitInto is OpenUnit with the AEAD already built, so hot loops do not
// rebuild the cipher per unit.
func openUnitInto(aead cipher.AEAD, sealed, dst, aad []byte) ([]byte, error) {
	nonce, body := sealed[:aead.NonceSize()], sealed[aead.NonceSize():]
	out, err := aead.Open(dst[:0], nonce, body, aad)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDamage, err)
	}
	return out, nil
}

// UnitPlainLen is the plaintext length of unit index i for a container.
func UnitPlainLen(index, plaintextSize, unitSize int64) int64 {
	if index < 0 || plaintextSize <= 0 || unitSize <= 0 {
		return 0
	}
	remaining := plaintextSize - index*unitSize
	if remaining <= 0 {
		return 0
	}
	if remaining > unitSize {
		return unitSize
	}
	return remaining
}
