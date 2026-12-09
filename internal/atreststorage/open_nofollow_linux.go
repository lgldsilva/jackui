//go:build linux

package atreststorage

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// openNoSymlink opens path refusing a symlink at the final component in the
// kernel (O_NOFOLLOW), then re-checks the inode as defence in depth.
func openNoSymlink(path string, flag int, perm os.FileMode) (*os.File, error) {
	f, err := os.OpenFile(path, flag|syscall.O_NOFOLLOW, perm)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, fmt.Errorf("%w: %q is a symlink", ErrLayout, path)
		}
		return nil, err
	}
	return sameFileCheck(f, path)
}
