package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/lgldsilva/jackui/internal/config"
)

// Path-level helpers for code that works on absolute paths (moves, promote,
// uploads, dedup) rather than (mount, rel) pairs. Each one decides from the
// PATH whether it sits inside an encrypted mount and then goes through the
// crypto layer or the plain filesystem, so a caller can never put plaintext
// into an encrypted mount, or read ciphertext as content, by picking the wrong
// primitive.

// PathInfo is a crypto-aware stat: plaintext size for an encrypted file.
type PathInfo struct {
	IsDir bool
	Size  int64
}

// EncryptedMountOf returns the name of the encrypted mount holding abs.
func (b *Browser) EncryptedMountOf(abs string) (string, bool) {
	m, ok := config.EncryptedMountForPath(b.effectiveMounts(), abs)
	return m.Name, ok
}

// pathCrypto returns the crypto implementation when abs is inside an encrypted
// mount: (nil, false, nil) for a plaintext path, ErrEncryptionUnavailable when
// the mount is encrypted but no key store is wired (fail closed).
func (b *Browser) pathCrypto(abs string) (MountCrypto, bool, error) {
	if _, ok := b.EncryptedMountOf(abs); !ok {
		return nil, false, nil
	}
	c := b.cryptoImpl()
	if c == nil {
		return nil, true, ErrEncryptionUnavailable
	}
	return c, true, nil
}

// StatPath stats abs through the layer that owns it.
func (b *Browser) StatPath(abs string) (PathInfo, error) {
	c, enc, err := b.pathCrypto(abs)
	if err != nil {
		return PathInfo{}, err
	}
	if enc {
		e, err := c.Stat(abs)
		if err != nil {
			return PathInfo{}, err
		}
		return PathInfo{IsDir: e.IsDir, Size: e.Size}, nil
	}
	st, err := os.Stat(abs)
	if err != nil {
		return PathInfo{}, err
	}
	return PathInfo{IsDir: st.IsDir(), Size: st.Size()}, nil
}

// OpenPath opens a file for reading: the decrypted view on an encrypted mount.
func (b *Browser) OpenPath(abs string) (io.ReadSeekCloser, int64, error) {
	c, enc, err := b.pathCrypto(abs)
	if err != nil {
		return nil, 0, err
	}
	if enc {
		return c.OpenRead(abs)
	}
	// #nosec G304 -- callers resolve abs through Browser.ResolvePath (traversal/symlink guard)
	f, err := os.Open(abs)
	if err != nil {
		return nil, 0, err
	}
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		_ = f.Close()
		if err == nil {
			err = fmt.Errorf("local: %q is a directory", filepath.Base(abs))
		}
		return nil, 0, err
	}
	return f, st.Size(), nil
}

// ListPath lists a directory's plaintext entries.
func (b *Browser) ListPath(abs string) ([]CryptoEntry, error) {
	c, enc, err := b.pathCrypto(abs)
	if err != nil {
		return nil, err
	}
	if enc {
		return c.List(abs)
	}
	dirEntries, err := os.ReadDir(abs)
	if err != nil {
		return nil, err
	}
	out := make([]CryptoEntry, 0, len(dirEntries))
	for _, d := range dirEntries {
		e := CryptoEntry{Name: d.Name(), IsDir: d.IsDir()}
		if !e.IsDir {
			if info, ierr := d.Info(); ierr == nil {
				e.Size = info.Size()
			}
		}
		out = append(out, e)
	}
	return out, nil
}

// MkdirPath creates abs and its parents (protected directories on an
// encrypted mount).
func (b *Browser) MkdirPath(abs string) error {
	c, enc, err := b.pathCrypto(abs)
	if err != nil {
		return err
	}
	if enc {
		_, err := c.EnsurePath(abs, true)
		return err
	}
	// #nosec G301 -- media dir; 0755 intentional so the media server can read it
	return os.MkdirAll(abs, 0o755)
}

// RemovePath deletes a file or a subtree.
func (b *Browser) RemovePath(abs string) error {
	c, enc, err := b.pathCrypto(abs)
	if err != nil {
		return err
	}
	if enc {
		return c.Remove(abs)
	}
	return os.RemoveAll(abs)
}

// ErrCrossMountRename reports a rename between two different mounts or
// encryption settings; those need a copy (see the handlers' transfer).
var ErrCrossMountRename = errors.New("local: rename crosses an encryption boundary")

// ErrRenameNeedsCopy reports an entry that cannot be renamed in place (a
// legacy plaintext entry still waiting for migration): the caller copies it
// through the sealing path instead.
var ErrRenameNeedsCopy = errors.New("local: entry must be copied, not renamed")

// RenameEncrypted renames src to dst inside one encrypted mount, keeping the
// content (and, for a directory, every descendant name) as it is.
func (b *Browser) RenameEncrypted(src, dst string) error {
	srcMount, srcEnc := b.EncryptedMountOf(src)
	dstMount, dstEnc := b.EncryptedMountOf(dst)
	if !srcEnc || !dstEnc || srcMount != dstMount {
		return ErrCrossMountRename
	}
	c := b.cryptoImpl()
	if c == nil {
		return ErrEncryptionUnavailable
	}
	return c.Rename(src, dst)
}

// CreateFromReader writes src.Size bytes from src.R into a NEW file at abs:
// sealed on an encrypted mount, an fsynced scratch file renamed into place on a
// plaintext one. An existing abs is refused with fs.ErrExist on both.
func (b *Browser) CreateFromReader(ctx context.Context, abs string, src SealSource) error {
	c, enc, err := b.pathCrypto(abs)
	if err != nil {
		return err
	}
	if enc {
		return c.SealFrom(ctx, abs, src)
	}
	return writePlainExclusive(abs, src)
}

// writePlainExclusive copies exactly src.Size bytes into a scratch file next
// to abs, fsyncs it and renames it into place, refusing an existing abs.
func writePlainExclusive(abs string, src SealSource) error {
	if _, err := os.Lstat(abs); err == nil {
		return fmt.Errorf("%w: %s", fs.ErrExist, filepath.Base(abs))
	}
	dir := filepath.Dir(abs)
	// #nosec G301 -- media dir; 0755 intentional so the media server can read it
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".jackui-write-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := copyExact(tmp, src); err != nil {
		_ = tmp.Close()
		return err
	}
	// On the open descriptor (not by path): media file, 0644 so the media
	// server can read it.
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, abs)
}

// copyExact copies src.Size bytes and fails when the source is shorter or
// longer, reporting progress through src.OnBytes.
func copyExact(dst io.Writer, src SealSource) error {
	n, err := io.Copy(dst, progressReader{r: io.LimitReader(src.R, src.Size+1), onBytes: src.OnBytes})
	if err != nil {
		return err
	}
	if n != src.Size {
		return fmt.Errorf("local: source size changed (%d/%d bytes)", n, src.Size)
	}
	return nil
}

// progressReader reports every successful read to onBytes (nil-safe).
type progressReader struct {
	r       io.Reader
	onBytes func(int64)
}

func (p progressReader) Read(buf []byte) (int, error) {
	n, err := p.r.Read(buf)
	if n > 0 && p.onBytes != nil {
		p.onBytes(int64(n))
	}
	return n, err
}
