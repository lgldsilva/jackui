// Package vault owns JackUI's at-rest key material and the access rules that
// decide who may open an encrypted mount. It is deliberately split in two:
//
//   - keys.go: pure cryptographic envelope logic (master key, per-user
//     identity, mount scope key, wraps). No database.
//   - access.go: a pure decision function (mount allow-list, per-user subpath
//     ownership, explicit shares). No database either; the caller loads the
//     rows.
//
// The store that persists these envelopes lives with the migrations
// (internal/db) and is wired by cmd/server; keeping vault free of SQL makes the
// security-critical rules testable without Postgres.
//
// Envelope:
//
//	master key (env)  seals → per-user X25519 private key
//	master key (env)  seals → mount scope key
//	user public key   wraps  → mount scope key (one wrap per allowed user)
//	scope key         seals  → file key, inside each container header
//
// A wrap is a nacl/box anonymous seal: the sender is ephemeral, so wrapping for
// a new recipient needs only that recipient's public key. Opening needs the
// recipient's private key, which is unsealed with the master key.
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"

	"golang.org/x/crypto/curve25519"
	"golang.org/x/crypto/nacl/box"

	"github.com/lgldsilva/jackui/internal/atrest"
)

// KeySize is the AES-256/X25519 key size used everywhere.
const KeySize = atrest.KeySize

const (
	userAAD  = "jackui/atrest/user/v1"
	scopeAAD = "jackui/atrest/scope/v1"
)

// Errors are distinguishable so callers can fail closed with an actionable
// message. None of them ever carries key material.
var (
	// ErrMasterKey reports an unusable master key (wrong size).
	ErrMasterKey = errors.New("vault: invalid master key")
	// ErrIdentity reports a sealed identity that cannot be opened: wrong master
	// key, or the row belongs to another user.
	ErrIdentity = errors.New("vault: identity cannot be opened")
	// ErrEnvelope reports a damaged wrap or sealed key.
	ErrEnvelope = errors.New("vault: key envelope is damaged")
)

// MasterKey seals every long-lived key. It comes from
// JACKUI_ATREST_MASTER_KEY and is never persisted by the application.
type MasterKey struct{ raw [KeySize]byte }

// NewMasterKey validates and copies raw.
func NewMasterKey(raw []byte) (MasterKey, error) {
	var m MasterKey
	if len(raw) != KeySize {
		return m, fmt.Errorf("%w: %d bytes", ErrMasterKey, len(raw))
	}
	copy(m.raw[:], raw)
	return m, nil
}

// gcm builds the AEAD over the master key.
func (m MasterKey) gcm() (cipher.AEAD, error) {
	block, err := aes.NewCipher(m.raw[:])
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMasterKey, err)
	}
	return cipher.NewGCM(block)
}

// seal encrypts plaintext under the master key with a fresh nonce and AAD.
func (m MasterKey) seal(aad, plaintext []byte) ([]byte, error) {
	aead, err := m.gcm()
	if err != nil {
		return nil, err
	}
	out := make([]byte, aead.NonceSize(), aead.NonceSize()+len(plaintext)+aead.Overhead())
	if _, err := rand.Read(out); err != nil {
		return nil, fmt.Errorf("vault: nonce: %w", err)
	}
	return aead.Seal(out, out[:aead.NonceSize()], plaintext, aad), nil
}

// open reverses seal; a failed tag is ErrEnvelope (damaged row or wrong master
// key — indistinguishable, as GCM tags always are).
func (m MasterKey) open(aad, sealed []byte) ([]byte, error) {
	aead, err := m.gcm()
	if err != nil {
		return nil, err
	}
	if len(sealed) < aead.NonceSize()+aead.Overhead() {
		return nil, ErrEnvelope
	}
	nonce, body := sealed[:aead.NonceSize()], sealed[aead.NonceSize():]
	out, err := aead.Open(nil, nonce, body, aad)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrEnvelope, err)
	}
	return out, nil
}

// SealIdentity protects a user's private key. The AAD binds it to the user id,
// so a row copied onto another user cannot be opened.
func (m MasterKey) SealIdentity(userID int64, identity *Identity) ([]byte, error) {
	if identity == nil {
		return nil, ErrIdentity
	}
	return m.seal(userAADB(userID), identity.Private[:])
}

// OpenIdentity unseals a user's identity from its stored public key and sealed
// private key.
func (m MasterKey) OpenIdentity(userID int64, public, sealed []byte) (*Identity, error) {
	if len(public) != KeySize {
		return nil, fmt.Errorf("%w: public key %d bytes", ErrIdentity, len(public))
	}
	priv, err := m.open(userAADB(userID), sealed)
	if err != nil {
		return nil, fmt.Errorf("%w: wrong master key or damaged row: %v", ErrIdentity, err)
	}
	if len(priv) != KeySize {
		return nil, ErrIdentity
	}
	id := &Identity{}
	copy(id.Public[:], public)
	copy(id.Private[:], priv)
	// The public half only ever wraps; a swapped or corrupted public key would
	// route grants to a key the server cannot control. Refuse the pair instead.
	derived, err := DerivePublic(id.Private)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrIdentity, err)
	}
	if derived != id.Public {
		return nil, fmt.Errorf("%w: public key does not match private key", ErrIdentity)
	}
	return id, nil
}

// SealScopeKey protects a mount's scope key under the master key. mountName is
// the AAD: a renamed mount cannot silently reuse another mount's sealed key.
func (m MasterKey) SealScopeKey(mountName string, scopeKey []byte) ([]byte, error) {
	if len(scopeKey) != KeySize {
		return nil, fmt.Errorf("%w: scope key %d bytes", ErrEnvelope, len(scopeKey))
	}
	if mountName == "" {
		return nil, fmt.Errorf("%w: empty mount name", ErrEnvelope)
	}
	return m.seal([]byte(scopeAAD+"\x00"+mountName), scopeKey)
}

// OpenScopeKey unseals a mount's scope key.
func (m MasterKey) OpenScopeKey(mountName string, sealed []byte) ([]byte, error) {
	out, err := m.open([]byte(scopeAAD+"\x00"+mountName), sealed)
	if err != nil {
		return nil, err
	}
	if len(out) != KeySize {
		return nil, ErrEnvelope
	}
	return out, nil
}

// Identity is one user's X25519 key pair. The public half is stored in the
// clear (it only wraps, never opens); the private half is sealed by the master
// key.
type Identity struct {
	Public  [KeySize]byte
	Private [KeySize]byte
}

// NewIdentity generates a user key pair.
func NewIdentity() (*Identity, error) {
	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("vault: identity: %w", err)
	}
	return &Identity{Public: *pub, Private: *priv}, nil
}

// WrapForRecipient wraps a scope key for a recipient identified by its public
// key. It is anonymous (ephemeral sender): granting access never needs the
// recipient's private key, the server stores the recipient's public key only.
func WrapForRecipient(recipient [KeySize]byte, scopeKey []byte) ([]byte, error) {
	if len(scopeKey) != KeySize {
		return nil, fmt.Errorf("%w: scope key %d bytes", ErrEnvelope, len(scopeKey))
	}
	return box.SealAnonymous(nil, scopeKey, &recipient, rand.Reader)
}

// UnwrapScopeKey opens a wrap addressed to this identity.
func (id *Identity) UnwrapScopeKey(wrapped []byte) ([]byte, error) {
	if id == nil {
		return nil, ErrIdentity
	}
	out, ok := box.OpenAnonymous(nil, wrapped, &id.Public, &id.Private)
	if !ok || len(out) != KeySize {
		return nil, ErrEnvelope
	}
	return out, nil
}

// NewScopeKey generates a mount scope key.
func NewScopeKey() ([]byte, error) { return atrest.NewKey() }

// DerivePublic re-derives the public key from a private one. It is used to
// verify a stored identity row (public and private must belong together).
func DerivePublic(private [KeySize]byte) ([KeySize]byte, error) {
	var out [KeySize]byte
	pub, err := curve25519.X25519(private[:], curve25519.Basepoint)
	if err != nil {
		return out, fmt.Errorf("vault: derive public: %w", err)
	}
	copy(out[:], pub)
	return out, nil
}

// String redacts the master key in logs and error formatting.
// redacted is what key material prints as, so it never reaches a log.
const redacted = "[REDACTED]"

func (m MasterKey) String() string { return redacted }

// GoString redacts the master key under %#v.
func (m MasterKey) GoString() string { return redacted }

// String redacts the identity in logs and error formatting.
func (id Identity) String() string { return redacted }

// GoString redacts the identity under %#v.
func (id Identity) GoString() string { return redacted }

// userAADB renders the identity AAD.
func userAADB(userID int64) []byte {
	b := make([]byte, len(userAAD)+8)
	copy(b, userAAD)
	binary.BigEndian.PutUint64(b[len(userAAD):], uint64(userID))
	return b
}
