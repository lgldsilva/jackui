package drivecrypt

import (
	"bytes"
	"errors"
	"io"
	"math/rand/v2"
	"testing"
)

func encryptedFixture(t *testing.T, plain []byte) (*Cipher, []byte) {
	t.Helper()
	c, err := New("password", "salt")
	if err != nil {
		t.Fatal(err)
	}
	enc, err := io.ReadAll(c.EncryptReader(bytes.NewReader(plain), DeriveNonce(c, "k"), int64(len(plain))))
	if err != nil {
		t.Fatal(err)
	}
	return c, enc
}

func decryptAt(c *Cipher, enc []byte, offset int64) ([]byte, error) {
	r, err := c.DecryptReaderAt(enc[:HeaderSize], bytes.NewReader(enc[CipherOffset(offset):]), offset)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

func TestDecryptReaderAtBlockEdges(t *testing.T) {
	plain := make([]byte, 3*BlockSize+17)
	fillRandom(plain, 1)
	c, enc := encryptedFixture(t, plain)
	for _, off := range []int64{0, 1, BlockSize - 1, BlockSize, BlockSize + 1, 3 * BlockSize, int64(len(plain)) - 1, int64(len(plain))} {
		got, err := decryptAt(c, enc, off)
		if err != nil || !bytes.Equal(got, plain[off:]) {
			t.Errorf("offset %d: %d bytes, err %v; want %d equal bytes", off, len(got), err, len(plain[off:]))
		}
	}
}

// Property: for any size and offset, reading at the offset is reading the
// whole file and dropping what comes before it.
func TestDecryptReaderAtIsASuffix(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 9))
	for i := range 60 {
		plain := make([]byte, rng.IntN(4*BlockSize)+1)
		fillRandom(plain, uint64(i))
		c, enc := encryptedFixture(t, plain)
		off := rng.Int64N(int64(len(plain)) + 1)
		got, err := decryptAt(c, enc, off)
		if err != nil || !bytes.Equal(got, plain[off:]) {
			t.Fatalf("size %d offset %d: %d bytes, err %v", len(plain), off, len(got), err)
		}
	}
}

func TestDecryptReaderAtRefusesBadInput(t *testing.T) {
	plain := make([]byte, 2*BlockSize)
	c, enc := encryptedFixture(t, plain)
	if _, err := c.DecryptReaderAt(enc[:HeaderSize-1], bytes.NewReader(nil), 0); !errors.Is(err, ErrNotEncrypted) {
		t.Errorf("short header: %v", err)
	}
	if _, err := c.DecryptReaderAt(make([]byte, HeaderSize), bytes.NewReader(nil), 0); !errors.Is(err, ErrNotEncrypted) {
		t.Errorf("no magic: %v", err)
	}
	if _, err := c.DecryptReaderAt(enc[:HeaderSize], bytes.NewReader(nil), -1); err == nil {
		t.Error("negative offset accepted")
	}
	// The bytes of another position never decrypt.
	r, err := c.DecryptReaderAt(enc[:HeaderSize], bytes.NewReader(enc[CipherOffset(0):]), BlockSize)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(r); !errors.Is(err, ErrCorrupt) || len(got) != 0 {
		t.Errorf("block out of place: %d bytes, err %v", len(got), err)
	}
}

func fillRandom(b []byte, seed uint64) {
	rng := rand.New(rand.NewPCG(seed, 1))
	for i := range b {
		b[i] = byte(rng.Uint32())
	}
}
