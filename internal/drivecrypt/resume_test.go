package drivecrypt

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

type resumableBytes struct {
	data    []byte
	pos     int64
	retStep int64
}

func (r *resumableBytes) Read(p []byte) (int, error) {
	if r.pos >= int64(len(r.data)) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.pos:])
	r.pos += int64(n)
	return n, nil
}

func (r *resumableBytes) ResumeTo(offset int64) (int64, error) {
	if r.retStep > 0 {
		r.pos = r.retStep
		return r.retStep, nil
	}
	r.pos = offset
	return offset, nil
}

func TestNonceAddMatchesIncrement(t *testing.T) {
	var a, b Nonce
	a[0], b[0] = 0xfe, 0xfe
	for i := 0; i < 600; i++ {
		a.increment()
	}
	b.add(600)
	if a != b {
		t.Fatalf("add(600)=%x, increment*600=%x", b, a)
	}
}

func TestEncryptReaderResumeMatchesFullEncryption(t *testing.T) {
	c, err := New("test-password", "")
	if err != nil {
		t.Fatal(err)
	}
	plain := make([]byte, 3*BlockSize+123)
	for i := range plain {
		plain[i] = byte(i*31 + 7)
	}
	nonce := DeriveNonce(c, "acc\x00dest\x00key")
	full, err := io.ReadAll(c.EncryptReader(bytes.NewReader(plain), nonce, int64(len(plain))))
	if err != nil {
		t.Fatal(err)
	}

	for _, blocks := range []int64{1, 2, 3} {
		cipherOffset := int64(headerSize) + blocks*(blockSize+blockOverhead) + 42
		src := &resumableBytes{data: plain}
		enc := c.EncryptReader(src, nonce, int64(len(plain)))
		skipped, err := enc.(interface{ ResumeTo(int64) (int64, error) }).ResumeTo(cipherOffset)
		if err != nil {
			t.Fatalf("blocks=%d ResumeTo: %v", blocks, err)
		}
		wantSkipped := int64(headerSize) + blocks*(blockSize+blockOverhead)
		if skipped != wantSkipped {
			t.Fatalf("blocks=%d skipped=%d, want %d", blocks, skipped, wantSkipped)
		}
		rest, err := io.ReadAll(enc)
		if err != nil {
			t.Fatalf("blocks=%d ReadAll: %v", blocks, err)
		}
		got := append(append([]byte(nil), full[:skipped]...), rest...)
		if !bytes.Equal(got, full) {
			t.Fatalf("blocks=%d resumed ciphertext differs from full encryption", blocks)
		}
	}
}

func TestEncryptReaderResumeEdgeCases(t *testing.T) {
	c, err := New("test-password", "")
	if err != nil {
		t.Fatal(err)
	}
	plain := make([]byte, 2*BlockSize)
	nonce := DeriveNonce(c, "edge")

	// Non-resumable reader returns (0, nil).
	e1 := c.EncryptReader(bytes.NewReader(plain), nonce, int64(len(plain)))
	if n, err := e1.(interface{ ResumeTo(int64) (int64, error) }).ResumeTo(100 << 10); n != 0 || err != nil {
		t.Fatalf("non-resumable: got (%d, %v), want (0, nil)", n, err)
	}

	// Offset smaller than header returns (0, nil).
	e2 := c.EncryptReader(&resumableBytes{data: plain}, nonce, int64(len(plain)))
	if n, err := e2.(interface{ ResumeTo(int64) (int64, error) }).ResumeTo(int64(headerSize - 1)); n != 0 || err != nil {
		t.Fatalf("short offset: got (%d, %v), want (0, nil)", n, err)
	}

	// Unaligned plaintext resume returns ErrUnalignedResume.
	e3 := c.EncryptReader(&resumableBytes{data: plain, retStep: 123}, nonce, int64(len(plain)))
	if _, err := e3.(interface{ ResumeTo(int64) (int64, error) }).ResumeTo(int64(headerSize) + blockSize + blockOverhead); !errors.Is(err, ErrUnalignedResume) {
		t.Fatalf("unaligned: err=%v, want ErrUnalignedResume", err)
	}

	// Already started reader refuses resume with (0, nil).
	e4 := c.EncryptReader(&resumableBytes{data: plain}, nonce, int64(len(plain)))
	var one [1]byte
	if _, err := e4.Read(one[:]); err != nil {
		t.Fatal(err)
	}
	if n, err := e4.(interface{ ResumeTo(int64) (int64, error) }).ResumeTo(int64(headerSize) + blockSize + blockOverhead); n != 0 || err != nil {
		t.Fatalf("started: got (%d, %v), want (0, nil)", n, err)
	}
}
