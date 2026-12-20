package drivecrypt

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"testing"
)

func mustNew(t *testing.T) *Cipher {
	t.Helper()
	c, err := New(testPassword, testSalt)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

var errOutputLimit = errors.New("drivecrypt test: reader exceeded expected byte limit")

// readBounded reads up to maxBytes from r, failing fast if a buggy or mutated
// reader emits unbounded output or loops returning (0, nil) without progress.
func readBounded(r io.Reader, maxBytes int64) ([]byte, error) {
	const maxZeroReads = 16
	out := make([]byte, 0)
	buf := make([]byte, 32*1024)
	zeroReads := 0
	for {
		n, err := r.Read(buf)
		if n > 0 {
			zeroReads = 0
			if int64(len(out))+int64(n) > maxBytes {
				return out, errOutputLimit
			}
			out = append(out, buf[:n]...)
		} else if err == nil {
			zeroReads++
			if zeroReads >= maxZeroReads {
				return out, io.ErrNoProgress
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return out, nil
			}
			return out, err
		}
	}
}

func encrypt(t *testing.T, c *Cipher, plain []byte, nonce Nonce) []byte {
	t.Helper()
	out, err := readBounded(c.EncryptReader(bytes.NewReader(plain), nonce, int64(len(plain))), EncryptedSize(int64(len(plain))))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRoundTripAndSizes(t *testing.T) {
	c := mustNew(t)
	for _, n := range interopSizes {
		plain := make([]byte, n)
		_, _ = rand.Read(plain)
		enc := encrypt(t, c, plain, DeriveNonce(c, "k"))
		if got := DecryptedSize(int64(len(enc))); got != int64(n) {
			t.Fatalf("DecryptedSize(EncryptedSize(%d)) = %d", n, got)
		}
		dec, err := readBounded(c.DecryptReader(bytes.NewReader(enc)), int64(n))
		if err != nil || !bytes.Equal(dec, plain) {
			t.Fatalf("size %d: round trip failed: %v", n, err)
		}
	}
	if DecryptedSize(5) != -1 || DecryptedSize(int64(headerSize+blockOverhead)) != -1 {
		t.Fatal("an impossible ciphertext size must report -1")
	}
}

// A resumed upload re-reads the body from byte zero and discards what Drive
// already holds: the prefix must be byte-identical, so the nonce is a pure
// function of the upload key.
func TestSameKeySameCiphertext(t *testing.T) {
	c := mustNew(t)
	plain := bytes.Repeat([]byte("jackui"), 40000)
	a := encrypt(t, c, plain, DeriveNonce(c, "swarm/abc/1"))
	b := encrypt(t, c, plain, DeriveNonce(c, "swarm/abc/1"))
	if !bytes.Equal(a, b) {
		t.Fatal("same key produced different ciphertext")
	}
	if bytes.Equal(a, encrypt(t, c, plain, DeriveNonce(c, "swarm/abc/2"))) {
		t.Fatal("different keys produced the same ciphertext")
	}
	other, _ := New("another password", testSalt)
	if DeriveNonce(other, "swarm/abc/1") == DeriveNonce(c, "swarm/abc/1") {
		t.Fatal("the nonce must depend on the secret, not only on the key")
	}
}

func TestTamperAndWrongKeyFail(t *testing.T) {
	c := mustNew(t)
	plain := make([]byte, blockSize+10)
	enc := encrypt(t, c, plain, DeriveNonce(c, "k"))
	enc[headerSize+100] ^= 1
	if _, err := readBounded(c.DecryptReader(bytes.NewReader(enc)), int64(len(plain))); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("tampered block: err = %v, want ErrCorrupt", err)
	}
	enc = encrypt(t, c, plain, DeriveNonce(c, "k"))
	other, _ := New("wrong", testSalt)
	if _, err := readBounded(other.DecryptReader(bytes.NewReader(enc)), int64(len(plain))); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("wrong key: err = %v, want ErrCorrupt", err)
	}
	if _, err := readBounded(c.DecryptReader(bytes.NewReader([]byte("not an rclone file at all, long enough"))), 64); !errors.Is(err, ErrNotEncrypted) {
		t.Fatalf("plain file: err = %v, want ErrNotEncrypted", err)
	}
	if _, err := readBounded(c.DecryptReader(bytes.NewReader(enc[:headerSize+5])), int64(len(plain))); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("truncated block: err = %v, want ErrCorrupt", err)
	}
}

func TestNames(t *testing.T) {
	c := mustNew(t)
	a1, a2 := c.EncryptName("a"), c.EncryptName("a")
	if a1 == c.EncryptName("b") || a1 != a2 {
		t.Fatal("name encryption must be deterministic and injective")
	}
	if got := c.EncryptPath("x/y"); got != c.EncryptName("x")+"/"+c.EncryptName("y") {
		t.Fatalf("EncryptPath = %q", got)
	}
	if c.EncryptPath("") != "" {
		t.Fatal("the destination root stays the root")
	}
	if _, err := New("", ""); err == nil {
		t.Fatal("an empty password must be refused")
	}
}

// failAfter yields n bytes, then err.
type failAfter struct {
	n   int
	err error
}

func (f *failAfter) Read(p []byte) (int, error) {
	if f.n == 0 {
		return 0, f.err
	}
	if len(p) > f.n {
		p = p[:f.n]
	}
	for i := range p {
		p[i] = 'x'
	}
	f.n -= len(p)
	return len(p), nil
}

// Regression: a source failing (or ending early) mid-block must not emit a
// short sealed block. With the derived nonce a retry re-seals that block
// index in full under the same nonce, so a short one already sent would
// leave a corrupt object and reuse the secretbox key stream.
func TestEncryptNeverSealsAPartialBlock(t *testing.T) {
	c, err := New("pw", "salt")
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("source failed")
	for name, tc := range map[string]struct {
		src     io.Reader
		wantErr error
	}{
		"error mid second block": {&failAfter{n: blockSize + 100, err: boom}, boom},
		"early end":              {&failAfter{n: blockSize + 100, err: io.EOF}, io.ErrUnexpectedEOF},
	} {
		t.Run(name, func(t *testing.T) {
			out, err := readBounded(c.EncryptReader(tc.src, Nonce{}, 3*blockSize), EncryptedSize(3*blockSize))
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err=%v, want %v", err, tc.wantErr)
			}
			if want := headerSize + blockSize + blockOverhead; len(out) != want {
				t.Fatalf("emitted %d bytes, want header + one whole block = %d", len(out), want)
			}
		})
	}
}

func TestEncryptStopsAtSize(t *testing.T) {
	c, err := New("pw", "")
	if err != nil {
		t.Fatal(err)
	}
	out, err := readBounded(c.EncryptReader(&failAfter{n: 1 << 20, err: io.EOF}, Nonce{}, 10), EncryptedSize(10))
	if err != nil || int64(len(out)) != EncryptedSize(10) {
		t.Fatalf("len=%d err=%v, want %d", len(out), err, EncryptedSize(10))
	}
}

// Regression: a transfer cut mid-block (net/http's io.ErrUnexpectedEOF on a
// body short of its Content-Length) is the transport's error, retryable, not
// ErrCorrupt (which the readback treats as a terminal mismatch).
func TestDecryptCutTransferIsNotCorrupt(t *testing.T) {
	c, err := New("pw", "")
	if err != nil {
		t.Fatal(err)
	}
	enc, err := readBounded(c.EncryptReader(bytes.NewReader(make([]byte, 3*blockSize)), Nonce{}, 3*blockSize), EncryptedSize(3*blockSize))
	if err != nil {
		t.Fatal(err)
	}
	cut := io.MultiReader(bytes.NewReader(enc[:headerSize+blockSize+blockOverhead+500]), &failAfter{err: io.ErrUnexpectedEOF})
	_, err = readBounded(c.DecryptReader(cut), 3*blockSize)
	if !errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, ErrCorrupt) {
		t.Fatalf("err=%v, want the transport's io.ErrUnexpectedEOF", err)
	}
}

type repeatByteReader byte

func (r repeatByteReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(r)
	}
	return len(p), nil
}

type zeroProgressReader struct{}

func (zeroProgressReader) Read([]byte) (int, error) { return 0, nil }

func TestReadBoundedFailsFast(t *testing.T) {
	if _, err := readBounded(repeatByteReader('a'), 1024); !errors.Is(err, errOutputLimit) {
		t.Fatalf("infinite output: err=%v, want errOutputLimit", err)
	}
	if _, err := readBounded(zeroProgressReader{}, 1024); !errors.Is(err, io.ErrNoProgress) {
		t.Fatalf("zero progress: err=%v, want io.ErrNoProgress", err)
	}
}
