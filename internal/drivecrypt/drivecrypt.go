// Package drivecrypt writes and reads rclone's crypt format (file contents
// and "standard" base32 names), so a Drive folder JackUI uploads to can be
// mounted and played back with an rclone crypt remote using the same
// password and salt. Compatibility is proven against the real rclone binary
// (rclone_interop_test.go); see https://rclone.org/crypt/ for the format.
package drivecrypt

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"strings"

	"golang.org/x/crypto/scrypt"
)

const (
	magic         = "RCLONE\x00\x00"
	nonceSize     = 24
	headerSize    = len(magic) + nonceSize
	blockSize     = 64 * 1024
	blockOverhead = 16 // secretbox.Overhead
)

// defaultSalt is rclone's salt when password2 is not set.
var defaultSalt = []byte{0xA8, 0x0D, 0xF4, 0x3A, 0x8F, 0xBD, 0x03, 0x08, 0xA7, 0xCA, 0xB8, 0x3E, 0x58, 0x1F, 0x86, 0xB1}

// BlockSize is rclone crypt's plaintext block size (64 KiB). Resume
// checkpoints aligned to BlockSize can skip straight to a block boundary.
const BlockSize = blockSize

var (
	ErrNotEncrypted    = errors.New("drivecrypt: not an rclone crypt file")
	ErrCorrupt         = errors.New("drivecrypt: corrupt or wrong-key block")
	ErrUnalignedResume = errors.New("drivecrypt: source resumed to an offset not aligned to a block boundary")
)

// Nonce is a file's initial secretbox nonce.
type Nonce [nonceSize]byte

func (n *Nonce) increment() {
	for i := range n {
		n[i]++
		if n[i] != 0 {
			return
		}
	}
}

// add advances n by delta blocks using the same little-endian carry as increment.
func (n *Nonce) add(delta uint64) {
	var carry uint64 = delta
	for i := range n {
		if carry == 0 {
			return
		}
		sum := uint64(n[i]) + (carry & 0xff)
		n[i] = byte(sum)
		carry = (carry >> 8) + (sum >> 8)
	}
}

// Cipher holds the keys rclone derives from a password and salt.
type Cipher struct {
	dataKey   [32]byte
	nameKey   [32]byte
	nameTweak [16]byte
	block     cipher.Block
}

// New derives the keys exactly as rclone does (scrypt N=16384, r=8, p=1).
// salt is rclone's password2; "" means rclone's default salt.
func New(password, salt string) (*Cipher, error) {
	if password == "" {
		return nil, errors.New("drivecrypt: empty password")
	}
	s := defaultSalt
	if salt != "" {
		s = []byte(salt)
	}
	key, err := scrypt.Key([]byte(password), s, 16384, 8, 1, 32+32+16) // NOSONAR: rclone crypt's fixed parameters; others derive keys rclone cannot read
	if err != nil {
		return nil, err
	}
	c := &Cipher{}
	copy(c.dataKey[:], key[:32])
	copy(c.nameKey[:], key[32:64])
	copy(c.nameTweak[:], key[64:])
	if c.block, err = aes.NewCipher(c.nameKey[:]); err != nil {
		return nil, err
	}
	return c, nil
}

// DeriveNonce is the nonce of the object uploaded under key. rclone picks a
// random nonce; a keyed hash of the upload key is just as unpredictable to
// anyone without the password, and makes a retried or resumed upload of the
// same object byte-identical (the resumable upload discards a re-read prefix
// that must match what Drive already holds).
func DeriveNonce(c *Cipher, key string) Nonce {
	m := hmac.New(sha256.New, c.dataKey[:])
	m.Write([]byte("jackui-drivecrypt-nonce\x00" + key))
	var n Nonce
	copy(n[:], m.Sum(nil))
	return n
}

// EncryptedSize is the size of the encrypted form of a size-byte file.
func EncryptedSize(size int64) int64 {
	blocks := (size + blockSize - 1) / blockSize
	return int64(headerSize) + blocks*blockOverhead + size
}

// DecryptedSize inverts EncryptedSize; -1 for a size no encrypted file has.
func DecryptedSize(size int64) int64 {
	size -= int64(headerSize)
	if size < 0 {
		return -1
	}
	full := size / (blockSize + blockOverhead)
	rest := size % (blockSize + blockOverhead)
	if rest == 0 {
		return full * blockSize
	}
	if rest <= blockOverhead {
		return -1
	}
	return full*blockSize + rest - blockOverhead
}

var nameEncoding = base32.HexEncoding.WithPadding(base32.NoPadding)

// EncryptName encrypts one path segment like rclone's "standard" filename
// encryption: PKCS#7 pad, EME-AES with the name tweak, lowercase base32hex.
func (c *Cipher) EncryptName(name string) string {
	if name == "" {
		return ""
	}
	pad := aes.BlockSize - len(name)%aes.BlockSize
	padded := make([]byte, len(name)+pad)
	copy(padded, name)
	for i := len(name); i < len(padded); i++ {
		padded[i] = byte(pad)
	}
	return strings.ToLower(nameEncoding.EncodeToString(emeEncrypt(c.block, c.nameTweak[:], padded)))
}

// EncryptPath encrypts every '/'-separated segment of a relative path.
func (c *Cipher) EncryptPath(p string) string {
	if p == "" {
		return ""
	}
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = c.EncryptName(s)
	}
	return strings.Join(parts, "/")
}
