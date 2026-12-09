package atrest

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/hkdf"
)

// On-disk names of the per-directory metadata files. They are dot-prefixed so
// they never collide with a derived entry name and are easy to hide from
// listings before the mount is opened.
const (
	MarkerName = ".jenc"
	IndexName  = ".jenc.idx"

	nameKeyInfo = "jackui/atrest/names/v1"
	markerAAD   = "jackui/atrest/marker/v1"
	indexAAD    = "jackui/atrest/index/v1"
	dirIDSize   = 16
	nameDigest  = 16 // bytes fed to base64url; 128 bits of collision margin
)

// marker is the sealed per-directory metadata. DirID is the directory's stable
// identity: child names are derived from it, so a directory can be moved
// without rewriting its descendants.
type marker struct {
	Version uint8    `json:"v"`
	DirID   [16]byte `json:"id"`
	Name    string   `json:"n"`
}

// index maps an on-disk name to the plaintext name, for listing a directory.
type index struct {
	Version uint8             `json:"v"`
	Entries map[string]string `json:"e"`
}

// NameKey derives the mount's name-protection key from the scope key. It is a
// separate subkey so content and names never share key material.
func NameKey(scopeKey []byte) ([]byte, error) {
	key := make([]byte, KeySize)
	r := hkdf.New(sha256.New, scopeKey, nil, []byte(nameKeyInfo))
	if _, err := r.Read(key); err != nil {
		return nil, fmt.Errorf("atrest: name key: %w", err)
	}
	return key, nil
}

// NewDirID returns a fresh directory identity.
func NewDirID() ([16]byte, error) {
	id, err := NewFileID()
	if err != nil {
		return [16]byte{}, err
	}
	return id, nil
}

// DiskName derives the on-disk name of entry name inside the directory whose
// identity is dirID. Fixed 22 characters (16 bytes, base64url raw): no long-name
// limits, and the same name under different parents produces a different
// digest. The digest is one-way without nameKey.
func DiskName(nameKey []byte, dirID [16]byte, name string) string {
	mac := hmac.New(sha256.New, nameKey)
	mac.Write(dirID[:])
	mac.Write([]byte{0})
	mac.Write([]byte(name))
	sum := mac.Sum(nil)
	return base64.RawURLEncoding.EncodeToString(sum[:nameDigest])
}

// SealMarker renders a directory marker, binding dirID and name under the
// scope key.
func SealMarker(scopeKey, nameKey []byte, dirID [16]byte, name string) ([]byte, error) {
	m := marker{Version: FormatVersion, DirID: dirID, Name: name}
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("atrest: marker: %w", err)
	}
	return sealWithNonce(scopeKey, raw, []byte(markerAAD))
}

// OpenMarker parses and authenticates a directory marker. A failed tag is
// ErrDamage: the marker's key is the mount's scope key, already in hand, so the
// actionable meaning is "the metadata changed on disk".
func OpenMarker(scopeKey, raw []byte) (dirID [16]byte, name string, err error) {
	plain, err := openWithNonce(scopeKey, raw, []byte(markerAAD))
	if err != nil {
		if errors.Is(err, errAuthFailed) {
			return dirID, "", ErrDamage
		}
		return dirID, "", err
	}
	var m marker
	if err := json.Unmarshal(plain, &m); err != nil {
		return dirID, "", fmt.Errorf("%w: marker json", ErrFormat)
	}
	if m.Version != FormatVersion {
		return dirID, "", fmt.Errorf("%w: marker %d", ErrVersion, m.Version)
	}
	return m.DirID, m.Name, nil
}

// SealIndex renders the directory index for listing.
func SealIndex(scopeKey []byte, entries map[string]string) ([]byte, error) {
	if entries == nil {
		entries = map[string]string{}
	}
	raw, err := json.Marshal(index{Version: FormatVersion, Entries: entries})
	if err != nil {
		return nil, fmt.Errorf("atrest: index: %w", err)
	}
	return sealWithNonce(scopeKey, raw, []byte(indexAAD))
}

// OpenIndex parses and authenticates a directory index. A failed tag is
// ErrDamage (see OpenMarker).
func OpenIndex(scopeKey, raw []byte) (map[string]string, error) {
	plain, err := openWithNonce(scopeKey, raw, []byte(indexAAD))
	if err != nil {
		if errors.Is(err, errAuthFailed) {
			return nil, ErrDamage
		}
		return nil, err
	}
	var idx index
	if err := json.Unmarshal(plain, &idx); err != nil {
		return nil, fmt.Errorf("%w: index json", ErrFormat)
	}
	if idx.Version != FormatVersion {
		return nil, fmt.Errorf("%w: index %d", ErrVersion, idx.Version)
	}
	if idx.Entries == nil {
		idx.Entries = map[string]string{}
	}
	return idx.Entries, nil
}

// ErrName reports a path segment that cannot be mapped safely.
var ErrName = errors.New("atrest: invalid name")

// ValidateName rejects names that cannot be stored as one directory entry.
// Slashes, NUL and dot-only names are refused; the caller resolves paths before
// this point, so this is a structural check, not a traversal guard.
func ValidateName(name string) error {
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("%w: %q", ErrName, name)
	}
	if strings.ContainsAny(name, "/\\\x00") {
		return fmt.Errorf("%w: %q", ErrName, name)
	}
	return nil
}
