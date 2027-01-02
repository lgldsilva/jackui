package local

import (
	"os"
	"syscall"
	"time"
)

// changeTime is when the disk itself last saw the file change. Unlike the
// modification time, no program can set it back.
func changeTime(info os.FileInfo) time.Time {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return time.Unix(st.Ctim.Unix())
	}
	return time.Time{}
}

// linked: the file has other names, which change with this one.
func linked(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Nlink > 1
}
