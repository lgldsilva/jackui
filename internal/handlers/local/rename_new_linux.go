package local

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// renameNew renames src unless dst exists, atomically where the filesystem can;
// one that cannot (rclone, NFS) gets a look first and then the rename.
func renameNew(src, dst string) error {
	err := unix.Renameat2(unix.AT_FDCWD, src, unix.AT_FDCWD, dst, unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.ENOTSUP) {
		return renameAbsent(src, dst)
	}
	if err != nil {
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: err}
	}
	return nil
}
