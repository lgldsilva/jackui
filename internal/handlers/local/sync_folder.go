package local

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// syncFolder makes the names in dir survive a power cut. A variable so a test can
// have a disk that fails.
var syncFolder = func(dir string) error {
	// #nosec G304 -- a folder of a move whose paths were already validated
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = d.Sync()
	if closeErr := d.Close(); err == nil {
		err = closeErr
	}
	return err
}

// sync waits until the names in dir are on the disk. A remote mount may not know
// that order; any other failure counts there too.
func (c crossCopy) sync(dir string) error {
	err := syncFolder(dir)
	if c.remote && (errors.Is(err, errors.ErrUnsupported) || errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTTY)) {
		return nil
	}
	return err
}

// onRemote reports whether path, which may not exist yet, is on a remote mount.
// Not knowing is an error: what may be deleted depends on the answer.
func onRemote(path string) (bool, error) {
	for {
		remote, err := statRemoteFS(path)
		up := filepath.Dir(path)
		if !errors.Is(err, fs.ErrNotExist) || up == path {
			return remote, err
		}
		path = up
	}
}
