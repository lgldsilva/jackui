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
	return isSealedContainer(disk)
}

// isSealedContainer reports whether path starts with a container header. A
// legacy plaintext file at the same logical name is not "sealed".
func isSealedContainer(path string) bool {
	f, err := os.Open(path) // #nosec G304 -- resolved by the mount namespace
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, atrest.HeaderSize)
	n, _ := io.ReadFull(f, head)
	return atrest.IsEncrypted(head[:n])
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
