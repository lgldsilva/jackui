package downloadpurge

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/downloads"
)

// dataRoot is a download root as configured and with its symlinks resolved.
type dataRoot struct{ path, real string }

// dataRoots are the folders torrent data may be deleted from.
type dataRoots struct {
	local   []dataRoot // download root and piece cache
	shared  dataRoot   // zero when unset
	perUser string     // real download root when its children are users' folders
	mounted map[string]mountRoot
}

func (p *Purger) newDataRoots() dataRoots {
	r := dataRoots{mounted: map[string]mountRoot{}}
	for _, dir := range []string{p.downloadDir, p.dataDir} {
		if dir != "" {
			r.local = append(r.local, newDataRoot(dir))
		}
	}
	if p.sharedDir != "" {
		r.shared = newDataRoot(p.sharedDir)
	}
	if p.perUser && p.downloadDir != "" {
		r.perUser = newDataRoot(p.downloadDir).real
	}
	return r
}

func newDataRoot(dir string) dataRoot {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = filepath.Clean(dir)
	}
	// Bounded first: the shared library may sit on a mount that hangs.
	if _, err := boundedfs.Default.Stat(abs); err != nil {
		return dataRoot{abs, abs}
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		real = abs
	}
	return dataRoot{abs, real}
}

// rootFor returns the innermost root d's file at path may be deleted from. The
// shared library is one only for what auto-promote put there: an *arr row's data
// inside the folder the worker froze for it, whatever its category
// was changed to since.
func (r dataRoots) rootFor(d downloads.Download, path string) (best dataRoot, err error) {
	if d.Source == downloads.SourceArr && within(path, filepath.Clean(d.CompletionDest)) && r.promoted(d) {
		return r.shared, nil
	}
	for _, root := range r.local {
		if within(path, root.path) && len(root.path) > len(best.path) {
			best = root
		}
	}
	switch {
	case best.path == "":
		return best, errOutsideRoots
	// Only a library nested in the root tells a promotion apart by position.
	case r.shared.path != "" && r.shared.path != best.path && within(r.shared.path, best.path) && within(path, r.shared.path):
		return best, errPromoted
	}
	return best, nil
}

// promoted reports whether d's frozen folder is one auto-promote makes: directly
// in the library or in a category folder, and neither of these itself.
func (r dataRoots) promoted(d downloads.Download) bool {
	dest, lib := filepath.Clean(d.CompletionDest), r.shared.path
	if lib == "" || dest == downloads.PromoteDir(lib, d.Category) {
		return false
	}
	parent := filepath.Dir(dest)
	return parent == lib || filepath.Dir(parent) == lib
}

// container reports whether dir is a root, holds one, or is a user's folder.
func (r dataRoots) container(dir string) bool {
	roots := append([]dataRoot{r.shared}, r.local...)
	for _, m := range r.mounted {
		roots = append(roots, m.dataRoot)
	}
	for _, root := range roots {
		if root.path != "" && (within(root.path, dir) || within(root.real, dir)) {
			return true
		}
	}
	return r.perUser != "" && filepath.Dir(dir) == r.perUser
}

// stat and lstat are bounded outside the local roots, where a mount may hang; a
// slow local disk is waited for.
func (r dataRoots) stat(p string) (os.FileInfo, error) {
	if r.isLocal(p) {
		return os.Stat(p)
	}
	return boundedfs.Default.Stat(p)
}

func (r dataRoots) lstat(p string) (os.FileInfo, error) {
	if r.isLocal(p) {
		return os.Lstat(p)
	}
	return boundedfs.Default.Lstat(p)
}

func (r dataRoots) isLocal(p string) bool {
	for _, root := range r.local {
		if within(p, root.path) || within(p, root.real) {
			return true
		}
	}
	return false
}

// within reports whether p is dir or below it (both clean).
func within(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}
