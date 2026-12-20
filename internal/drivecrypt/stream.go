package drivecrypt

import (
	"errors"
	"io"

	"golang.org/x/crypto/nacl/secretbox"
)

// EncryptReader returns the encrypted form of exactly size bytes of r: the
// 32-byte header, then each 64 KiB block sealed with secretbox under an
// incrementing nonce.
//
// A block is sealed only once all its plaintext was read. A source that fails
// or ends early yields an error and never a short sealed block: with a nonce
// derived from the upload key, a retried upload re-seals the same block under
// the same nonce, so every sealed block must be the final one for its index
// (otherwise two different messages share one secretbox key stream and the
// resumed object mixes them).
func (c *Cipher) EncryptReader(r io.Reader, nonce Nonce, size int64) io.Reader {
	return &encrypter{c: c, src: r, baseNonce: nonce, nonce: nonce, size: size, left: size, buf: append([]byte(magic), nonce[:]...)}
}

type encrypter struct {
	c         *Cipher
	src       io.Reader
	baseNonce Nonce
	nonce     Nonce
	size      int64
	left      int64  // plaintext bytes still to seal
	buf       []byte // pending output
	plain     [blockSize]byte
	started   bool
	err       error
}

// ResumeTo skips straight to a 64 KiB plaintext block boundary at or before
// cipherOffset when the underlying reader supports ResumeTo(int64) (int64, error).
// It returns the corresponding ciphertext offset (header + sealed blocks).
func (e *encrypter) ResumeTo(cipherOffset int64) (int64, error) {
	if e.started || e.err != nil || cipherOffset < int64(headerSize) {
		return 0, nil
	}
	resumer, ok := e.src.(interface{ ResumeTo(int64) (int64, error) })
	if !ok {
		return 0, nil
	}
	targetBlocks := (cipherOffset - int64(headerSize)) / (blockSize + blockOverhead)
	if targetBlocks <= 0 {
		return 0, nil
	}
	plainTarget := targetBlocks * blockSize
	maxBlocks := e.size / blockSize
	if plainTarget > maxBlocks*blockSize {
		plainTarget = maxBlocks * blockSize
	}
	if plainTarget <= 0 {
		return 0, nil
	}
	plainSkipped, err := resumer.ResumeTo(plainTarget)
	if err != nil {
		e.err = err
		return 0, err
	}
	if plainSkipped <= 0 {
		return 0, nil
	}
	if plainSkipped > plainTarget || plainSkipped%blockSize != 0 {
		e.err = ErrUnalignedResume
		return 0, ErrUnalignedResume
	}
	blocks := plainSkipped / blockSize
	e.nonce = e.baseNonce
	e.nonce.add(uint64(blocks))
	e.left = e.size - plainSkipped
	e.buf = nil
	return int64(headerSize) + blocks*(blockSize+blockOverhead), nil
}

func (e *encrypter) Read(p []byte) (int, error) {
	e.started = true
	for len(e.buf) == 0 {
		if e.err != nil {
			return 0, e.err
		}
		e.err = e.fill()
	}
	n := copy(p, e.buf)
	e.buf = e.buf[n:]
	return n, nil
}

// fill seals the next block, or reports why there is none (io.EOF once size
// bytes were sealed).
func (e *encrypter) fill() error {
	if e.left <= 0 {
		return io.EOF
	}
	want := int64(blockSize)
	if e.left < want {
		want = e.left
	}
	if _, err := io.ReadFull(e.src, e.plain[:want]); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return err
	}
	e.buf = secretbox.Seal(e.buf[:0], e.plain[:want], (*[nonceSize]byte)(&e.nonce), &e.c.dataKey)
	e.nonce.increment()
	e.left -= want
	return nil
}

// DecryptReader returns the plaintext of an encrypted stream. A stream that
// is not rclone crypt reports ErrNotEncrypted; a block that fails
// authentication (tampered, truncated or another key) reports ErrCorrupt.
func (c *Cipher) DecryptReader(r io.Reader) io.Reader {
	return &decrypter{c: c, src: &sourceErr{r: r}}
}

// sourceErr remembers a failure the source itself reported (anything but a
// clean io.EOF, including its own io.ErrUnexpectedEOF, which net/http returns
// for a body cut short of its Content-Length). io.ReadFull reports a short
// last block and a broken transfer the same way; only the source can tell.
type sourceErr struct {
	r   io.Reader
	err error
}

func (s *sourceErr) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if err != nil && err != io.EOF && s.err == nil {
		s.err = err
	}
	return n, err
}

type decrypter struct {
	c       *Cipher
	src     *sourceErr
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
	if d.src.err != nil {
		return d.src.err // a broken transfer, not a short last block
	}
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
