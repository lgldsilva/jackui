package vault

import (
	"bytes"
	"crypto/rand"
	"errors"
	"testing"
)

// A row that authenticates under the master key but holds the wrong amount of
// key material is damaged, not "a short key": it must never open.
func TestOpenIdentityRefusesAPrivateKeyOfTheWrongSize(t *testing.T) {
	mk := validMaster(t)
	id, err := NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := mk.seal(userAADB(1), id.Private[:KeySize/2])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mk.OpenIdentity(1, id.Public[:], sealed); !errors.Is(err, ErrIdentity) {
		t.Fatalf("half-size private key opened: %v", err)
	}
}

func TestOpenScopeKeyRefusesAKeyOfTheWrongSize(t *testing.T) {
	mk := validMaster(t)
	sealed, err := mk.seal([]byte(scopeAAD+"\x00Media"), bytes.Repeat([]byte{9}, KeySize+1))
	if err != nil {
		t.Fatal(err)
	}
	if key, err := mk.OpenScopeKey("Media", sealed); !errors.Is(err, ErrEnvelope) || key != nil {
		t.Fatalf("oversized scope key opened: key=%v err=%v", key != nil, err)
	}
	// The same bytes under another mount's name are not even authentic.
	if _, err := mk.OpenScopeKey("Other", sealed); !errors.Is(err, ErrEnvelope) {
		t.Fatalf("sealed key opened under another mount name: %v", err)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("entropy exhausted") }

// Key generation must surface an exhausted entropy source instead of returning
// a zero or partial key pair. Only NewIdentity takes crypto/rand.Reader as a
// value, so only it can be driven this way (rand.Read itself is fatal on failure).
func TestNewIdentityReportsAnEntropyFailure(t *testing.T) {
	orig := rand.Reader
	rand.Reader = failingReader{}
	defer func() { rand.Reader = orig }()
	id, err := NewIdentity()
	if err == nil || id != nil {
		t.Fatalf("identity generated without entropy: id=%v err=%v", id != nil, err)
	}
}
