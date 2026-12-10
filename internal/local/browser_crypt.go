package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// ErrEncryptionUnavailable reports an encrypted mount requested while the
// process has no key store wired. It must fail closed: falling back to a raw
// open would serve ciphertext as media.
var ErrEncryptionUnavailable = errors.New("local: encrypted mount has no key store")

// MountCrypto maps a plaintext mount path to its protected on-disk form. It is
// implemented by the handlers' at-rest layer (name codec + container reader);
// the Browser only decides WHEN it applies, from the mount's Encrypt flag.
// CryptoEntry is one directory entry as the namespace sees it: plaintext name,
// kind and plaintext size (container header, not ciphertext length).
type CryptoEntry struct {
	Name  string
	IsDir bool
	Size  int64
}

type MountCrypto interface {
	// OpenRead returns a plaintext handle and the plaintext size for abs.
	OpenRead(abs string) (io.ReadSeekCloser, int64, error)
	// EnsurePath creates missing protected parents and returns the on-disk path
	// for a write. dir selects a directory target; a file target is not created.
	EnsurePath(abs string, dir bool) (string, error)
	// WriteFile creates or replaces a file with data, sealed before it becomes
	// visible. Used by editors once the mount is encrypted.
	WriteFile(abs string, data []byte) error
	// List maps a directory's protected names back to plaintext entries.
	List(abs string) ([]CryptoEntry, error)
	// Stat describes an existing entry (plaintext size for files). A missing
	// entry wraps fs.ErrNotExist.
	Stat(abs string) (CryptoEntry, error)
	// Rename moves src to dst inside ONE encrypted mount without rewriting
	// content; dst's parent must exist and dst must not.
	Rename(src, dst string) error
	// Remove deletes a file or a subtree together with its index entries.
	Remove(abs string) error
	// SealFrom writes src.Size plaintext bytes from src.R into a NEW file at
	// abs: staged, verified and only then published. fs.ErrExist when abs is
	// already there, returned BEFORE any byte of src.R is read.
	SealFrom(ctx context.Context, abs string, src SealSource) error
}

// SealSource is the plaintext stream SealFrom consumes. OnBytes (nil-safe)
// receives the bytes written, as deltas, for transfer progress.
type SealSource struct {
	R       io.Reader
	Size    int64
	OnBytes func(int64)
}

// SetCrypto installs the at-rest implementation (nil disables encrypted mounts).
func (b *Browser) SetCrypto(c MountCrypto) {
	b.mu.Lock()
	b.crypto = c
	b.mu.Unlock()
}

// MountEncrypted reports whether the named mount is configured encrypted.
func (b *Browser) MountEncrypted(name string) bool {
	for _, m := range b.effectiveMounts() {
		if m.Name == name {
			return m.Encrypt
		}
	}
	return false
}

// OpenFileFor resolves rel inside mount and returns a readable handle. For an
// encrypted mount it decrypts; for a plaintext mount it opens the file. Both
// go through ResolvePathFor, so traversal and symlink escapes are refused
// before any handle exists.
func (b *Browser) OpenFileFor(mount, rel, username string) (io.ReadSeekCloser, int64, error) {
	abs, err := b.ResolvePathFor(mount, rel, username)
	if err != nil {
		return nil, 0, err
	}
	if b.MountEncrypted(mount) {
		c := b.cryptoImpl()
		if c == nil {
			return nil, 0, ErrEncryptionUnavailable
		}
		return c.OpenRead(abs)
	}
	f, err := os.Open(abs)
	if err != nil {
		return nil, 0, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	if st.IsDir() {
		_ = f.Close()
		return nil, 0, fmt.Errorf("local: %q is a directory", rel)
	}
	return f, st.Size(), nil
}

// DiskPathForWrite resolves rel for a write and returns the path the caller must
// create. Encrypted mounts return the protected name with its parents ensured;
// plaintext mounts create the destination directory and return the plain path.
// A directory target on an encrypted mount is created so listings work before
// the first file lands.
func (b *Browser) DiskPathForWrite(mount, rel, username string, dir bool) (string, error) {
	abs, err := b.ResolvePathFor(mount, rel, username)
	if err != nil {
		return "", err
	}
	if b.MountEncrypted(mount) {
		c := b.cryptoImpl()
		if c == nil {
			return "", ErrEncryptionUnavailable
		}
		return c.EnsurePath(abs, dir)
	}
	if dir {
		if err := os.MkdirAll(abs, 0o755); err != nil {
			return "", err
		}
		return abs, nil
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return "", err
	}
	return abs, nil
}

// WriteFileFor writes data to rel through the crypto layer (encrypted mounts) or
// atomically on disk (plaintext mounts).
func (b *Browser) WriteFileFor(mount, rel, username string, data []byte) error {
	abs, err := b.ResolvePathFor(mount, rel, username)
	if err != nil {
		return err
	}
	if err := b.writeFileAt(mount, abs, data); err != nil {
		return err
	}
	// A new file must show in the folder's next listing.
	b.InvalidatePath(filepath.Dir(abs))
	return nil
}

func (b *Browser) writeFileAt(mount, abs string, data []byte) error {
	if b.MountEncrypted(mount) {
		c := b.cryptoImpl()
		if c == nil {
			return ErrEncryptionUnavailable
		}
		return c.WriteFile(abs, data)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(abs), ".jackui-write-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, abs)
}

// CanWriteEncrypted reports whether encrypted editing is wired.
func (b *Browser) CanWriteEncrypted() bool { return b.cryptoImpl() != nil }

// cryptoImpl reads the installed implementation under the lock.
func (b *Browser) cryptoImpl() MountCrypto {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.crypto
}
