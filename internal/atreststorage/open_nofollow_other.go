//go:build !linux

package atreststorage

import "os"

// openNoSymlink opens path and relies on the Lstat comparison only: O_NOFOLLOW
// is not portable, and the component walk before the open covers the parents.
func openNoSymlink(path string, flag int, perm os.FileMode) (*os.File, error) {
	f, err := os.OpenFile(path, flag, perm)
	if err != nil {
		return nil, err
	}
	return sameFileCheck(f, path)
}
