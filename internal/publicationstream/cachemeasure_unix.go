//go:build unix

package publicationstream

import (
	"os"
	"syscall"
)

// allocatedOf is the bytes the filesystem allocated for the file (st_blocks
// are 512-byte units). A file with more than one hard link shares its blocks
// with another name — evicting it from the cache frees nothing — so none of
// it is discounted.
func allocatedOf(fi os.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Blocks > 0 && st.Nlink == 1 {
		return int64(st.Blocks) * 512
	}
	return 0
}
