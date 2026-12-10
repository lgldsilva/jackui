package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/lgldsilva/jackui/internal/atrestfs"
	"github.com/lgldsilva/jackui/internal/encmigrate"
	"github.com/lgldsilva/jackui/internal/local"
)

// Mutating half of browserCrypto (local.MountCrypto): stat, rename, remove and
// streaming writes, all through the mount's namespace so names stay protected
// and content is sealed before it becomes visible.

// namespaceAt maps abs to its mount's namespace and the mount-relative path.
func (c *browserCrypto) namespaceAt(abs string) (*atrestfs.Namespace, []byte, string, error) {
	mountName, _, rel, err := c.mountForPath(abs)
	if err != nil {
		return nil, nil, "", err
	}
	ns, key, _, err := c.resolver.NamespaceFor(mountName)
	if err != nil {
		return nil, nil, "", err
	}
	return ns, key, rel, nil
}

// Stat describes an existing entry: kind and plaintext size.
func (c *browserCrypto) Stat(abs string) (local.CryptoEntry, error) {
	ns, _, rel, err := c.namespaceAt(abs)
	if err != nil {
		return local.CryptoEntry{}, err
	}
	disk, err := ns.Resolve(rel)
	if err != nil {
		return local.CryptoEntry{}, err
	}
	st, err := os.Stat(disk)
	if err != nil {
		return local.CryptoEntry{}, err
	}
	e := local.CryptoEntry{Name: filepath.Base(abs), IsDir: st.IsDir()}
	if !e.IsDir {
		e.Size = plainSizeAt(disk)
	}
	return e, nil
}

// Rename moves an entry inside one encrypted mount; only the moved entry's own
// protected name changes (descendants derive from the directory identity).
func (c *browserCrypto) Rename(src, dst string) error {
	srcNS, _, srcRel, err := c.namespaceAt(src)
	if err != nil {
		return err
	}
	dstNS, _, dstRel, err := c.namespaceAt(dst)
	if err != nil {
		return err
	}
	if srcNS != dstNS {
		return fmt.Errorf("at-rest: rename across mounts: %w", local.ErrCrossMountRename)
	}
	err = srcNS.Rename(srcRel, dstRel)
	if errors.Is(err, atrestfs.ErrLegacyEntry) {
		return fmt.Errorf("%w: %w", local.ErrRenameNeedsCopy, err)
	}
	return err
}

// Remove deletes a file or subtree and drops its index entry.
func (c *browserCrypto) Remove(abs string) error {
	ns, _, rel, err := c.namespaceAt(abs)
	if err != nil {
		return err
	}
	return ns.Remove(rel)
}

// SealFrom streams src into a new, verified container at abs.
func (c *browserCrypto) SealFrom(ctx context.Context, abs string, src local.SealSource) error {
	ns, key, rel, err := c.namespaceAt(abs)
	if err != nil {
		return err
	}
	_, err = encmigrate.SealReader(ctx, ns, key, src.R, src.Size, rel, src.OnBytes)
	return err
}
