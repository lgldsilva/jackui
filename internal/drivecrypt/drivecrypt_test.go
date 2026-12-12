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

func encrypt(t *testing.T, c *Cipher, plain []byte, nonce Nonce) []byte {
	t.Helper()
	out, err := io.ReadAll(c.EncryptReader(bytes.NewReader(plain), nonce))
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
		dec, err := io.ReadAll(c.DecryptReader(bytes.NewReader(enc)))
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
	if _, err := io.ReadAll(c.DecryptReader(bytes.NewReader(enc))); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("tampered block: err = %v, want ErrCorrupt", err)
	}
	enc = encrypt(t, c, plain, DeriveNonce(c, "k"))
	other, _ := New("wrong", testSalt)
	if _, err := io.ReadAll(other.DecryptReader(bytes.NewReader(enc))); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("wrong key: err = %v, want ErrCorrupt", err)
	}
	if _, err := io.ReadAll(c.DecryptReader(bytes.NewReader([]byte("not an rclone file at all, long enough")))); !errors.Is(err, ErrNotEncrypted) {
		t.Fatalf("plain file: err = %v, want ErrNotEncrypted", err)
	}
	if _, err := io.ReadAll(c.DecryptReader(bytes.NewReader(enc[:headerSize+5]))); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("truncated block: err = %v, want ErrCorrupt", err)
	}
}

func TestNames(t *testing.T) {
	c := mustNew(t)
	if c.EncryptName("a") == c.EncryptName("b") || c.EncryptName("a") != c.EncryptName("a") {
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
