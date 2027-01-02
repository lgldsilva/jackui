package local

import (
	"errors"
	"os"
	"syscall"
)

// restrictMode takes from the copy at path what its source does not allow, and
// returns its state after that. A filesystem without permissions has nothing to
// take; any other failure is an error.
func restrictMode(path string, source os.FileMode) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Perm()&^source.Perm() == 0 {
		return info, err
	}
	err = os.Chmod(path, info.Mode()&^os.ModePerm|info.Mode().Perm()&source.Perm())
	if err != nil && !errors.Is(err, syscall.EPERM) && !errors.Is(err, errors.ErrUnsupported) {
		return nil, err
	}
	return os.Lstat(path)
}

var removeFile = os.Remove

// FailRemovalsForTesting makes every source of a move undeletable until restore is
// called: permissions do not stop root, which tests may run as.
func FailRemovalsForTesting(err error) (restore func()) {
	old := removeFile
	removeFile = func(string) error { return err }
	return func() { removeFile = old }
}
