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
	retZero bool
	retErr  error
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
	if r.retErr != nil {
		return 0, r.retErr
	}
	if r.retZero {
		return 0, nil
	}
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
	full, err := readBounded(c.EncryptReader(bytes.NewReader(plain), nonce, int64(len(plain))), EncryptedSize(int64(len(plain))))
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
		rest, err := readBounded(enc, int64(len(full))-skipped)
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

	// Offset past header but before first full sealed block returns (0, nil).
	e5 := c.EncryptReader(&resumableBytes{data: plain}, nonce, int64(len(plain)))
	if n, err := e5.(interface{ ResumeTo(int64) (int64, error) }).ResumeTo(int64(headerSize) + 10); n != 0 || err != nil {
		t.Fatalf("sub-block offset: got (%d, %v), want (0, nil)", n, err)
	}

	// File smaller than one block returns (0, nil).
	small := make([]byte, 128)
	e6 := c.EncryptReader(&resumableBytes{data: small}, nonce, int64(len(small)))
	if n, err := e6.(interface{ ResumeTo(int64) (int64, error) }).ResumeTo(int64(headerSize) + blockSize + blockOverhead); n != 0 || err != nil {
		t.Fatalf("small file: got (%d, %v), want (0, nil)", n, err)
	}

	// Offset beyond file size clamps to max full blocks.
	e7 := c.EncryptReader(&resumableBytes{data: plain}, nonce, int64(len(plain)))
	wantMax := int64(headerSize) + 2*(blockSize+blockOverhead)
	if n, err := e7.(interface{ ResumeTo(int64) (int64, error) }).ResumeTo(wantMax * 4); n != wantMax || err != nil {
		t.Fatalf("clamped: got (%d, %v), want (%d, nil)", n, err, wantMax)
	}

	// Underlying resumer returning (0, nil) leaves encrypter at byte 0.
	e8 := c.EncryptReader(&resumableBytes{data: plain, retZero: true}, nonce, int64(len(plain)))
	if n, err := e8.(interface{ ResumeTo(int64) (int64, error) }).ResumeTo(int64(headerSize) + blockSize + blockOverhead); n != 0 || err != nil {
		t.Fatalf("zero skip: got (%d, %v), want (0, nil)", n, err)
	}

	// Underlying resumer error propagates and sticks.
	boom := errors.New("boom")
	e9 := c.EncryptReader(&resumableBytes{data: plain, retErr: boom}, nonce, int64(len(plain)))
	if _, err := e9.(interface{ ResumeTo(int64) (int64, error) }).ResumeTo(int64(headerSize) + blockSize + blockOverhead); !errors.Is(err, boom) {
		t.Fatalf("err propagate: got %v, want %v", err, boom)
	}
}
