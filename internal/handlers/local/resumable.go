package local

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// Resumable reports that nothing at dst differs from src: each file of src is
// either absent there or byte-identical. Going on then neither overwrites other
// content nor deletes a source that was never copied. It reads both copies, but
// only when a resumed move finds its destination occupied.
func Resumable(src, dst string) (bool, error) {
	same := true
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		ok, present, err := compatible(path, filepath.Join(dst, rel), d.IsDir())
		switch {
		case err != nil:
			return err
		case !ok:
			same = false
			return filepath.SkipAll
		case !present && d.IsDir():
			return filepath.SkipDir
		}
		return nil
	})
	return same && err == nil, err
}

// compatible reports whether dst may receive src: it is absent, a directory for
// a directory, or an identical file.
func compatible(src, dst string, dir bool) (ok, present bool, err error) {
	di, err := os.Lstat(dst)
	if errors.Is(err, fs.ErrNotExist) {
		return true, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if dir {
		return di.IsDir(), true, nil
	}
	si, err := os.Stat(src)
	if err != nil {
		return false, true, err
	}
	if !di.Mode().IsRegular() || di.Size() != si.Size() {
		return false, true, nil
	}
	ok, err = sameBytes(context.Background(), src, dst)
	return ok, true, err
}

func sameBytes(ctx context.Context, a, b string) (bool, error) {
	// #nosec G304 -- both paths come from a validated promote plan
	fa, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer func() { _ = fa.Close() }()
	// #nosec G304 -- both paths come from a validated promote plan
	fb, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer func() { _ = fb.Close() }()
	bufA, bufB := make([]byte, 1<<20), make([]byte, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		na, errA := io.ReadFull(fa, bufA)
		nb, errB := io.ReadFull(fb, bufB)
		if err := readFailure(errA, errB); err != nil {
			return false, err
		}
		if !bytes.Equal(bufA[:na], bufB[:nb]) {
			return false, nil
		}
		if errA != nil {
			return true, nil // both reached the end
		}
	}
}

// readFailure is the first error that is not just the end of a file.
func readFailure(errs ...error) error {
	for _, err := range errs {
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return err
		}
	}
	return nil
}
