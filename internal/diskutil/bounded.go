package diskutil

import (
	"os"
	"path/filepath"
	"syscall"

	"github.com/lgldsilva/jackui/internal/boundedfs"
)

// usageInfo carries a statfs answer through boundedfs, which only knows stats.
type usageInfo struct {
	os.FileInfo
	free, total int64
}

var usageFS = newUsageFS(usageOfNearest)

func newUsageFS(usage boundedfs.StatFunc) *boundedfs.FS {
	return boundedfs.NewWith(boundedfs.DefaultTimeout, usage, os.Lstat)
}

// BoundedUsage is Usage with a deadline, so a wedged FUSE mount cannot hang the
// caller. path may not exist yet: its nearest existing ancestor answers. ok is
// false when the figure is unusable (the stat failed or hung, or the mount
// reports no capacity): the caller must then act as if space were available.
func BoundedUsage(path string) (free int64, ok bool) { return boundedUsage(usageFS, path) }

func boundedUsage(fs *boundedfs.FS, path string) (free int64, ok bool) {
	fi, err := fs.Stat(filepath.Clean(path))
	if err != nil {
		return 0, false
	}
	u, is := fi.(usageInfo)
	return u.free, is && u.total > 0 && u.free >= 0
}

// BoundedAllocated returns the bytes the filesystem really allocated to the
// file at path (a sparse file counts only its written blocks); 0 when it does
// not exist. ok is false when the stat hung.
func BoundedAllocated(path string) (n int64, ok bool) {
	fi, err := usageFS.Lstat(path)
	if err != nil {
		return 0, os.IsNotExist(err)
	}
	return allocatedBytes(fi), true
}

func usageOfNearest(path string) (os.FileInfo, error) {
	for {
		_, err := os.Stat(path)
		parent := filepath.Dir(path)
		if err == nil || !os.IsNotExist(err) || parent == path {
			break
		}
		path = parent
	}
	free, total := Usage(path)
	return usageInfo{free: free, total: total}, nil
}
func allocatedBytes(fi os.FileInfo) int64 {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || !fi.Mode().IsRegular() {
		return 0
	}
	return st.Blocks * 512
}
