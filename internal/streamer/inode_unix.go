//go:build !windows

package streamer

import (
	"os"
	"syscall"
)

// inodeOf is 0 when the file system does not say.
func inodeOf(fi os.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Ino
	}
	return 0
}
