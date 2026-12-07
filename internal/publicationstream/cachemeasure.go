package publicationstream

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// cacheUsage is what a cache directory already holds, measured read-only
// (Lstat, no link followed) before the disk reservation: logical is the sum
// of the regular files' sizes, allocated the bytes the filesystem already
// allocated for them — bytes statfs no longer reports available, so the
// reservation does not charge them again. A hole of a sparse file is not
// allocated and stays charged.
// The filesystem's own metadata blocks for a file (extent tree, xattrs) are
// counted as allocated: a few KiB at most, inside the coordinator's margin.
type cacheUsage struct{ logical, allocated int64 }

// measureCache measures dir; a directory that does not exist yet holds
// nothing. Links and irregular entries are not followed or counted (the
// checks after the reservation refuse them).
func measureCache(dir string) (cacheUsage, error) {
	var u cacheUsage
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == dir && errors.Is(err, fs.ErrNotExist) {
				return filepath.SkipAll
			}
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		u.logical += fi.Size()
		u.allocated += min(fi.Size(), allocatedOf(fi))
		return nil
	})
	if err != nil {
		return cacheUsage{}, fmt.Errorf("%w: measuring cache dir %s: %v", ErrAdmission, dir, err)
	}
	return u, nil
}
