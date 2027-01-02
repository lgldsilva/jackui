package local

import "os"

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
