package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/lgldsilva/jackui/internal/atrest"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/encmigrate"
)

// EncryptedSink implements downloads.EncryptionResolver for cache-then-move:
// a completed download headed for an encrypted mount is sealed from the
// plaintext cache into the mount's namespace. nil,nil means plaintext.
func (r *atrestStorageResolver) EncryptedSink(destDir string) (downloads.EncryptedSink, error) {
	m, ok := encryptedMountFor(r.mounts(), destDir)
	if !ok {
		return nil, nil
	}
	scoped, err := r.namespace(m)
	if err != nil {
		return nil, err
	}
	return &mountSink{mount: m, scoped: scoped}, nil
}

// mountSink seals files into one encrypted mount.
type mountSink struct {
	mount  config.ExternalMount
	scoped *scopedNamespace
}

func (s *mountSink) Seal(ctx context.Context, src, dst string, onBytes func(int64)) error {
	rel, err := mountRel(s.mount, dst)
	if err != nil {
		return err
	}
	_, err = encmigrate.SealFile(ctx, s.scoped.ns, s.scoped.key, src, rel, onBytes)
	return err
}

func (s *mountSink) Sealed(dst string) bool {
	rel, err := mountRel(s.mount, dst)
	if err != nil {
		return false
	}
	disk, err := s.scoped.ns.Resolve(rel)
	if err != nil {
		return false
	}
	return isSealedContainer(disk, s.scoped.key)
}

// PurgePartial implements downloads.EncryptedPurger: the container at the
// logical file dst is removed (with its index entry) only when it is an
// unfinished container of this scope; a finished one, a legacy plaintext file
// or a directory stays.
func (s *mountSink) PurgePartial(dst string) (bool, error) {
	rel, err := mountRel(s.mount, dst)
	if err != nil {
		return false, err
	}
	return s.scoped.ns.RemovePartial(rel)
}

// PruneEmptyDir implements downloads.EncryptedPurger: the logical directory
// dir goes only when it holds nothing but its namespace metadata.
func (s *mountSink) PruneEmptyDir(dir string) (bool, error) {
	rel, err := mountRel(s.mount, dir)
	if err != nil {
		return false, err
	}
	return s.scoped.ns.RemoveEmptyDir(rel)
}

// isSealedContainer reports whether path is a complete container of this
// scope: a valid header whose file key the scope key unwraps, and a sealed
// nonce in every unit (UnitsWritten: 12 bytes read per 16 KiB unit). The direct-to-destination adapter writes containers piece by
// piece, so "has a header" alone would accept one with holes that decrypt as
// zeros; a legacy plaintext file at the same logical name is not "sealed".
func isSealedContainer(path string, scopeKey []byte) bool {
	f, err := os.Open(path) // #nosec G304 -- resolved by the mount namespace
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, atrest.HeaderSize)
	if _, err := io.ReadFull(f, head); err != nil {
		return false
	}
	hdr, err := atrest.ParseHeader(head)
	if err != nil {
		return false
	}
	if _, err := atrest.UnwrapFileKey(head, scopeKey); err != nil {
		return false
	}
	sealed, err := atrest.UnitsWritten(f, hdr)
	return err == nil && sealed
}

// mountRel returns abs relative to the mount root, refusing the root itself
// and anything outside it.
func mountRel(m config.ExternalMount, abs string) (string, error) {
	rel, err := filepath.Rel(filepath.Clean(m.Path), filepath.Clean(abs))
	if err != nil {
		return "", fmt.Errorf("at-rest layout: %w", err)
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("at-rest layout: %q leaves the mount", abs)
	}
	return rel, nil
}
