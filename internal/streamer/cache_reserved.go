package streamer

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lgldsilva/jackui/internal/boundedfs"
)

// reservedTimeout bounds the reading of the configured folders: one may be on a
// mount that hangs.
const reservedTimeout = 10 * time.Second

// reservedFolders tells which cache entries lead to a configured folder.
type reservedFolders struct {
	dataDir string
	entries map[string]bool
	// same are those folders and everything above them, to recognise one that
	// has another path here (a bind mount).
	same []os.FileInfo
}

// findReserved fails when a folder cannot be read, unless it does not exist:
// then nobody can tell what an entry holds.
func findReserved(dataDir string, folders func() []string) (*reservedFolders, error) {
	r := &reservedFolders{dataDir: dataDir, entries: map[string]bool{}}
	if folders == nil {
		return r, nil
	}
	roots := cacheRoots(dataDir)
	seen := map[string]bool{}
	for _, folder := range folders() {
		if folder == "" {
			continue
		}
		real, err := boundedfs.Do(reservedTimeout, func(context.Context) (string, error) { return filepath.EvalSymlinks(folder) })
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		for _, p := range []string{folder, real} {
			if p == "" {
				continue
			}
			if name := entryOf(roots, p); name != "" {
				r.entries[name] = true
			}
			if err := r.addChain(p, seen); err != nil {
				return nil, err
			}
		}
	}
	return r, nil
}

func (r *reservedFolders) addChain(p string, seen map[string]bool) error {
	for p = filepath.Clean(p); !seen[p]; p = filepath.Dir(p) {
		seen[p] = true
		fi, err := boundedfs.Default.Stat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		r.same = append(r.same, fi)
	}
	return nil
}

func (r *reservedFolders) holds(name string) bool {
	if r.entries[name] {
		return true
	}
	fi, err := os.Stat(filepath.Join(r.dataDir, name))
	if err != nil {
		return true
	}
	for _, other := range r.same {
		if os.SameFile(fi, other) {
			return true
		}
	}
	return false
}

// cacheRoots is the cache folder as configured and as it really is.
func cacheRoots(dataDir string) []string {
	roots := []string{filepath.Clean(dataDir)}
	if real, err := filepath.EvalSymlinks(dataDir); err == nil && real != roots[0] {
		roots = append(roots, real)
	}
	return roots
}

// entryOf is the cache entry that is path or contains it, "" when none does.
func entryOf(roots []string, path string) string {
	path = filepath.Clean(path)
	for _, root := range roots {
		if rel, ok := strings.CutPrefix(path, strings.TrimSuffix(root, string(filepath.Separator))+string(filepath.Separator)); ok {
			name, _, _ := strings.Cut(rel, string(filepath.Separator))
			return name
		}
	}
	return ""
}
