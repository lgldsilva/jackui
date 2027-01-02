package local

import (
	"os"
	"syscall"
)

// removeDir removes an empty folder, and nothing else that took its name.
func removeDir(dir string) error {
	if err := syscall.Rmdir(dir); err != nil {
		return &os.PathError{Op: "rmdir", Path: dir, Err: err}
	}
	return nil
}
