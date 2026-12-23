package diskutil

import (
	"os"

	"golang.org/x/sys/unix"
)

// RemoveEmptyDir removes dir if it is an empty folder. os.Remove would also remove
// a file that took its place meanwhile.
func RemoveEmptyDir(dir string) error {
	if err := unix.Rmdir(dir); err != nil {
		return &os.PathError{Op: "rmdir", Path: dir, Err: err}
	}
	return nil
}
