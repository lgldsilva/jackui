package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/lgldsilva/jackui/internal/atrest"
	"github.com/lgldsilva/jackui/internal/atrestfs"
	"github.com/lgldsilva/jackui/internal/local"
)

// browserCrypto implements local.MountCrypto on top of the boot resolver: it
// maps a plaintext mount path to its protected name and returns the decrypted
// view. It is the production counterpart of the fake used in tests.
type browserCrypto struct {
	resolver *atrestStorageResolver
}

func newBrowserCrypto(r *atrestStorageResolver) *browserCrypto { return &browserCrypto{resolver: r} }

var _ local.MountCrypto = (*browserCrypto)(nil)

// mountForPath finds the encrypted mount containing abs and the relative path.
func (c *browserCrypto) mountForPath(abs string) (mountName, root, rel string, err error) {
	m, ok := encryptedMountFor(c.resolver.mounts(), abs)
	if !ok {
		return "", "", "", fmt.Errorf("at-rest: %q is not inside an encrypted mount", abs)
	}
	rel, err = filepath.Rel(filepath.Clean(m.Path), filepath.Clean(abs))
	if err != nil {
		return "", "", "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", "", "", fmt.Errorf("at-rest: %q leaves the mount", abs)
	}
	if rel == "." {
		rel = "" // the mount root itself (List/EnsureDir)
	}
	return m.Name, m.Path, rel, nil
}

// OpenRead returns the decrypted view of an encrypted file.
func (c *browserCrypto) OpenRead(abs string) (io.ReadSeekCloser, int64, error) {
	mountName, _, rel, err := c.mountForPath(abs)
	if err != nil {
		return nil, 0, err
	}
	ns, key, _, err := c.resolver.NamespaceFor(mountName)
	if err != nil {
		return nil, 0, err
	}
	disk, err := ns.Resolve(rel)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(disk)
	if err != nil {
		return nil, 0, err
	}
	// Legacy plaintext entries stay readable until the migration runs.
	head := make([]byte, len(atrest.Magic))
	if n, herr := f.ReadAt(head, 0); herr != nil && n < len(atrest.Magic) {
		_ = f.Close()
		return nil, 0, herr
	}
	if !atrest.IsEncrypted(head) {
		if _, serr := f.Seek(0, 0); serr != nil {
			_ = f.Close()
			return nil, 0, serr
		}
		st, serr := f.Stat()
		if serr != nil {
			_ = f.Close()
			return nil, 0, serr
		}
		return f, st.Size(), nil
	}
	raw := make([]byte, atrest.HeaderSize)
	if _, err := f.ReadAt(raw, 0); err != nil {
		_ = f.Close()
		return nil, 0, fmt.Errorf("at-rest: header %s: %w", rel, err)
	}
	hdr, err := atrest.ParseHeader(raw)
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	fileKey, err := atrest.UnwrapFileKey(raw, key)
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	return atrest.NewReadSeeker(f, hdr, fileKey, f), hdr.PlaintextSize, nil
}

// List returns the directory's plaintext entries with plaintext sizes.
func (c *browserCrypto) List(abs string) ([]local.CryptoEntry, error) {
	mountName, _, rel, err := c.mountForPath(abs)
	if err != nil {
		return nil, err
	}
	ns, _, _, err := c.resolver.NamespaceFor(mountName)
	if err != nil {
		return nil, err
	}
	entries, err := ns.List(rel)
	if err != nil {
		return nil, err
	}
	out := make([]local.CryptoEntry, 0, len(entries))
	for _, e := range entries {
		ce := local.CryptoEntry{Name: e.Name, IsDir: e.IsDir}
		if !e.IsDir {
			ce.Size = c.plainSize(ns, filepath.ToSlash(filepath.Join(rel, e.Name)))
		}
		out = append(out, ce)
	}
	return out, nil
}

// plainSize reports a file's plaintext size: header size for a container, raw
// size for a legacy file.
func (c *browserCrypto) plainSize(ns *atrestfs.Namespace, rel string) int64 {
	disk, err := ns.Resolve(rel)
	if err != nil {
		return 0
	}
	return plainSizeAt(disk)
}

// plainSizeAt sniffs a file's magic and returns its plaintext length.
func plainSizeAt(path string) int64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	head := make([]byte, len(atrest.Magic))
	if n, err := f.ReadAt(head, 0); err != nil && n < len(head) {
		return 0
	}
	if atrest.IsEncrypted(head) {
		raw := make([]byte, atrest.HeaderSize)
		if _, err := f.ReadAt(raw, 0); err != nil {
			return 0
		}
		h, err := atrest.ParseHeader(raw)
		if err != nil {
			return 0
		}
		return h.PlaintextSize
	}
	st, err := f.Stat()
	if err != nil {
		return 0
	}
	return st.Size()
}

// EnsurePath maps a write target, creating protected parents. A directory target
// is created; a file target is not.
func (c *browserCrypto) EnsurePath(abs string, dir bool) (string, error) {
	mountName, _, rel, err := c.mountForPath(abs)
	if err != nil {
		return "", err
	}
	ns, _, _, err := c.resolver.NamespaceFor(mountName)
	if err != nil {
		return "", err
	}
	if dir {
		return ns.EnsureDir(rel)
	}
	return ns.EnsureFile(rel)
}

// WriteFile creates or replaces a file with data. Size is known up front, so
// the container is written whole and sealed before the namespace publishes it.
func (c *browserCrypto) WriteFile(abs string, data []byte) error {
	mountName, _, rel, err := c.mountForPath(abs)
	if err != nil {
		return err
	}
	ns, key, _, err := c.resolver.NamespaceFor(mountName)
	if err != nil {
		return err
	}
	tmp, _, commit, abort, err := ns.StageFile(rel)
	if err != nil {
		return err
	}
	defer abort()
	f, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	w, err := atrest.Create(f, int64(len(data)), key, nil)
	if err != nil {
		_ = f.Close()
		return err
	}
	if len(data) > 0 {
		if _, err := w.WriteAt(data, 0); err != nil {
			_ = f.Close()
			return err
		}
		if err := w.SealRange(0, int64(len(data))); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := w.Close(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := commit(); err != nil {
		return err
	}
	return nil
}
