package encmigrate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/lgldsilva/jackui/internal/atrestfs"
)

// SealReader writes exactly size plaintext bytes from r into a NEW container
// at the mount-relative path rel. It is the streaming counterpart of SealFile
// for sources that are not a plaintext file on disk (an upload, or another
// encrypted mount's decrypted view): the container is staged, its decrypted
// view is hashed and compared with the bytes read from r, and only then is the
// name published. An entry that already resolves at rel is refused with
// fs.ErrExist, so a caller never overwrites by accident. The returned digest is
// the SHA-256 of the plaintext, for the caller's own end-to-end check.
func SealReader(ctx context.Context, ns *atrestfs.Namespace, scopeKey []byte, r io.Reader, size int64, rel string, onBytes func(int64)) ([]byte, error) {
	if ns == nil {
		return nil, errors.New("encmigrate: nil namespace")
	}
	if size < 0 {
		return nil, fmt.Errorf("encmigrate: negative size for %q", rel)
	}
	if _, err := ns.Resolve(rel); err == nil {
		return nil, fmt.Errorf("%w: %s", fs.ErrExist, rel)
	}
	tmp, _, commit, abort, err := ns.StageFile(rel)
	if err != nil {
		return nil, err
	}
	defer abort()
	sum, err := writeContainerFrom(ctx, r, tmp, scopeKey, size, onBytes)
	if err != nil {
		return nil, err
	}
	got, err := hashContainer(ctx, tmp, scopeKey)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(sum, got) {
		return nil, errors.New("verification failed: decrypted container differs from the source")
	}
	return sum, commit()
}

// writeContainerFrom streams r into a new container at dst and returns the
// SHA-256 of the plaintext it consumed. A source shorter or longer than size
// fails: the header already promised size bytes.
func writeContainerFrom(ctx context.Context, r io.Reader, dst string, scopeKey []byte, size int64, onBytes func(int64)) ([]byte, error) {
	out, err := os.OpenFile(dst, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	// One byte past size proves the source is not longer than declared.
	in := io.TeeReader(io.LimitReader(r, size+1), h)
	var last int64
	progress := func(p Progress) {
		report(onBytes, p.BytesDone-last)
		last = p.BytesDone
	}
	if err := closeWritable(out, fillContainer(ctx, in, out, scopeKey, size, progress, &Progress{})); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}
