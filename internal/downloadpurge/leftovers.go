package downloadpurge

import (
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// LogLeftovers looks through the download folder and the piece cache for files a
// crash left halfway through their removal, and logs them. It changes nothing:
// whether such a file should come back or go is for a person to say. Network disks
// are not searched.
func (p *Purger) LogLeftovers(stop <-chan struct{}) (found []string) {
	roots := p.newDataRoots()
	for _, root := range roots.local {
		if slices.ContainsFunc(roots.remote, func(m string) bool { return m != "/" && within(root.real, m) }) {
			continue
		}
		_ = filepath.WalkDir(root.real, func(path string, d fs.DirEntry, err error) error {
			select {
			case <-stop:
				return filepath.SkipAll
			default:
			}
			switch {
			case err != nil:
				return nil //nolint:nilerr // what cannot be read is not searched
			case d.IsDir() && !roots.isLocal(path):
				return filepath.SkipDir
			case strings.HasPrefix(d.Name(), removingPrefix) && !slices.Contains(found, path):
				found = append(found, path)
			}
			return nil
		})
	}
	for _, path := range found {
		if _, err := os.Lstat(path); err == nil { // else a removal running now
			log.Printf("downloads: %q was being removed when the server stopped; delete it, or rename it to keep it", path)
		}
	}
	return found
}
