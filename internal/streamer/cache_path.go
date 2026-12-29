package streamer

import (
	"os"
	"path/filepath"
)

// InCache tells whether a file is in the piece cache, by whatever name it is
// reached: anything there may be evicted, or go with its torrent. In doubt it is.
func (s *Streamer) InCache(path string) bool {
	if s == nil || s.cfg.DataDir == "" {
		return false
	}
	cache, err := os.Stat(s.cfg.DataDir)
	if err != nil {
		return !os.IsNotExist(err)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return true
	}
	for dir := filepath.Dir(real); ; dir = filepath.Dir(dir) {
		if fi, err := os.Stat(dir); err != nil || os.SameFile(fi, cache) {
			return true
		}
		if dir == filepath.Dir(dir) {
			return false
		}
	}
}
