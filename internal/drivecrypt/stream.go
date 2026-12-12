package drivecrypt

import (
	"errors"
	"io"

	"golang.org/x/crypto/nacl/secretbox"
)

// EncryptReader returns the encrypted form of r: the 32-byte header, then
// each 64 KiB block sealed with secretbox under an incrementing nonce.
func (c *Cipher) EncryptReader(r io.Reader, nonce Nonce) io.Reader {
	return &encrypter{c: c, src: r, nonce: nonce, buf: append([]byte(magic), nonce[:]...)}
}

type encrypter struct {
	c     *Cipher
	src   io.Reader
	nonce Nonce
	buf   []byte // pending output
	plain [blockSize]byte
	done  bool
	err   error
}

func (e *encrypter) Read(p []byte) (int, error) {
	for len(e.buf) == 0 {
		if e.done {
			return 0, e.err
		}
		e.fill()
	}
	n := copy(p, e.buf)
	e.buf = e.buf[n:]
	return n, nil
}

// fill seals the next block (a short block only at the end of the source).
func (e *encrypter) fill() {
	n, err := io.ReadFull(e.src, e.plain[:])
	if n > 0 {
		e.buf = secretbox.Seal(e.buf[:0], e.plain[:n], (*[nonceSize]byte)(&e.nonce), &e.c.dataKey)
		e.nonce.increment()
	}
	switch {
	case err == nil:
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		e.done, e.err = true, io.EOF
	default:
		e.done, e.err = true, err
	}
}

// DecryptReader returns the plaintext of an encrypted stream. A stream that
// is not rclone crypt reports ErrNotEncrypted; a block that fails
// authentication (tampered, truncated or another key) reports ErrCorrupt.
func (c *Cipher) DecryptReader(r io.Reader) io.Reader {
	return &decrypter{c: c, src: r}
}

type decrypter struct {
	c       *Cipher
	src     io.Reader
	started bool
	nonce   Nonce
	sealed  [blockSize + blockOverhead]byte
	buf     []byte
	err     error
}

func (d *decrypter) Read(p []byte) (int, error) {
	for len(d.buf) == 0 {
		if d.err != nil {
			return 0, d.err
		}
		d.err = d.next()
	}
	n := copy(p, d.buf)
	d.buf = d.buf[n:]
	return n, nil
}

func (d *decrypter) next() error {
	if !d.started {
		d.started = true
		var h [headerSize]byte
		if _, err := io.ReadFull(d.src, h[:]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return ErrNotEncrypted
			}
			return err
		}
		if string(h[:len(magic)]) != magic {
			return ErrNotEncrypted
		}
		copy(d.nonce[:], h[len(magic):])
	}
	n, err := io.ReadFull(d.src, d.sealed[:])
	if n == 0 && errors.Is(err, io.EOF) {
		return io.EOF
	}
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return err
	}
	if n <= blockOverhead {
		return ErrCorrupt
	}
	out, ok := secretbox.Open(d.buf[:0], d.sealed[:n], (*[nonceSize]byte)(&d.nonce), &d.c.dataKey)
	if !ok {
		return ErrCorrupt
	}
	d.nonce.increment()
	d.buf = out
	return nil
}
