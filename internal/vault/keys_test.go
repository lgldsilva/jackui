package vault

import (
	"bytes"
	"errors"
	"testing"
)

func validMaster(t *testing.T) MasterKey {
	t.Helper()
	m, err := NewMasterKey(bytes.Repeat([]byte{7}, KeySize))
	if err != nil {
		t.Fatalf("NewMasterKey: %v", err)
	}
	return m
}

func TestKeyMaterialRedacted(t *testing.T) {
	mk := validMaster(t)
	if mk.String() != "[REDACTED]" || mk.GoString() != "[REDACTED]" {
		t.Fatal("master key is printable")
	}
	id, err := NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if id.String() != "[REDACTED]" || id.GoString() != "[REDACTED]" {
		t.Fatal("identity is printable")
	}
}

func TestNewMasterKey(t *testing.T) {
	if _, err := NewMasterKey(nil); !errors.Is(err, ErrMasterKey) {
		t.Fatalf("nil key: %v", err)
	}
	if _, err := NewMasterKey(make([]byte, KeySize-1)); !errors.Is(err, ErrMasterKey) {
		t.Fatalf("short key: %v", err)
	}
	if _, err := NewMasterKey(make([]byte, KeySize+1)); !errors.Is(err, ErrMasterKey) {
		t.Fatalf("long key: %v", err)
	}
	if _, err := NewMasterKey(make([]byte, KeySize)); err != nil {
		t.Fatalf("valid key: %v", err)
	}
}

func TestIdentitySealOpen(t *testing.T) {
	mk := validMaster(t)
	id, err := NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := mk.SealIdentity(42, id)
	if err != nil {
		t.Fatalf("SealIdentity: %v", err)
	}
	got, err := mk.OpenIdentity(42, id.Public[:], sealed)
	if err != nil {
		t.Fatalf("OpenIdentity: %v", err)
	}
	if got.Public != id.Public || got.Private != id.Private {
		t.Fatal("identity round trip differs")
	}
	// The AAD binds the row to its user: copying it to another user fails.
	if _, err := mk.OpenIdentity(43, id.Public[:], sealed); !errors.Is(err, ErrIdentity) {
		t.Fatalf("wrong user: %v", err)
	}
	other, _ := NewMasterKey(bytes.Repeat([]byte{8}, KeySize))
	if _, err := other.OpenIdentity(42, id.Public[:], sealed); !errors.Is(err, ErrIdentity) {
		t.Fatalf("wrong master key: %v", err)
	}
	if _, err := mk.OpenIdentity(42, id.Public[:], []byte{1, 2, 3}); !errors.Is(err, ErrIdentity) {
		t.Fatalf("short envelope: %v", err)
	}
	if _, err := mk.OpenIdentity(42, id.Public[:KeySize-1], sealed); !errors.Is(err, ErrIdentity) {
		t.Fatalf("short public key: %v", err)
	}
	if _, err := mk.SealIdentity(42, nil); !errors.Is(err, ErrIdentity) {
		t.Fatalf("nil identity: %v", err)
	}
	// A swapped public key must be refused instead of routing wraps to it.
	otherID, _ := NewIdentity()
	if _, err := mk.OpenIdentity(42, otherID.Public[:], sealed); !errors.Is(err, ErrIdentity) {
		t.Fatalf("mismatched key pair: %v", err)
	}
}

func TestDerivePublicMatchesGenerated(t *testing.T) {
	id, err := NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	got, err := DerivePublic(id.Private)
	if err != nil {
		t.Fatal(err)
	}
	if got != id.Public {
		t.Fatal("derived public key differs from the generated pair")
	}
}

func TestScopeKeySealOpen(t *testing.T) {
	mk := validMaster(t)
	scope, err := NewScopeKey()
	if err != nil {
		t.Fatal(err)
	}
	if len(scope) != KeySize {
		t.Fatalf("scope key length = %d", len(scope))
	}
	sealed, err := mk.SealScopeKey("Media", scope)
	if err != nil {
		t.Fatalf("SealScopeKey: %v", err)
	}
	got, err := mk.OpenScopeKey("Media", sealed)
	if err != nil {
		t.Fatalf("OpenScopeKey: %v", err)
	}
	if !bytes.Equal(got, scope) {
		t.Fatal("scope key round trip differs")
	}
	if _, err := mk.OpenScopeKey("Movies", sealed); !errors.Is(err, ErrEnvelope) {
		t.Fatalf("renamed mount: %v", err)
	}
	if _, err := mk.SealScopeKey("", scope); !errors.Is(err, ErrEnvelope) {
		t.Fatalf("empty mount name: %v", err)
	}
	if _, err := mk.SealScopeKey("Media", []byte{1}); !errors.Is(err, ErrEnvelope) {
		t.Fatalf("short scope key: %v", err)
	}
}

func TestWrapForRecipient(t *testing.T) {
	recipient, err := NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	scope, err := NewScopeKey()
	if err != nil {
		t.Fatal(err)
	}
	wrapped, err := WrapForRecipient(recipient.Public, scope)
	if err != nil {
		t.Fatalf("WrapForRecipient: %v", err)
	}
	got, err := recipient.UnwrapScopeKey(wrapped)
	if err != nil {
		t.Fatalf("UnwrapScopeKey: %v", err)
	}
	if !bytes.Equal(got, scope) {
		t.Fatal("wrap round trip differs")
	}
	if _, err := other.UnwrapScopeKey(wrapped); !errors.Is(err, ErrEnvelope) {
		t.Fatalf("wrong recipient: %v", err)
	}
	wrapped[len(wrapped)-1] ^= 0xff
	if _, err := recipient.UnwrapScopeKey(wrapped); !errors.Is(err, ErrEnvelope) {
		t.Fatalf("tampered wrap: %v", err)
	}
	if _, err := WrapForRecipient(recipient.Public, []byte{1}); !errors.Is(err, ErrEnvelope) {
		t.Fatalf("short scope key: %v", err)
	}
	var nilIdentity *Identity
	if _, err := nilIdentity.UnwrapScopeKey([]byte{1}); !errors.Is(err, ErrIdentity) {
		t.Fatalf("nil identity: %v", err)
	}
}
