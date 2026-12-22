package downloadpurge

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/downloads"
)

// mountRoot is the folder of a mount files are deleted from.
type mountRoot struct {
	dataRoot
	offline bool // nothing in it when first looked at: a mount that is not there looks the same
}

// rootFor returns the root d's file at path may be deleted from: a download root,
// or else a mount of the caller, for the folder the worker froze for d alone.
// Data moved elsewhere since (promoted, renamed) is no longer in that folder.
func (r *dataRefs) rootFor(d downloads.Download, path string) (dataRoot, error) {
	root, err := r.roots.rootFor(d, path)
	if !errors.Is(err, errOutsideRoots) || r.mounts == nil || d.CompletionDest == "" || !within(path, filepath.Clean(d.CompletionDest)) {
		return root, err
	}
	place := d.DestBase
	if place == "" {
		place = d.CompletionDest
	}
	switch {
	case boundedfs.DriveMounts.Holds(path):
		return root, errDrivePath
	case r.roots.inLibrary(path):
		return root, errPromoted
	case r.down[place]:
		return root, errOffline
	}
	// Bounded, and before anything else looks at the mount: it may hang.
	if _, err := boundedfs.Default.Lstat(path); err != nil && !missing(err) {
		if errors.Is(err, os.ErrPermission) {
			return root, err
		}
		r.down[place] = true
		return root, errOffline
	}
	dir, ok := r.mounts.RootOf(path)
	if !ok {
		return root, errOutsideRoots
	}
	return r.mountedAt(dir, path)
}

func (r *dataRefs) mountedAt(dir, path string) (dataRoot, error) {
	m, known := r.roots.mounted[dir]
	if !known {
		m = mountRoot{newDataRoot(dir), nothingIn(dir)}
		r.roots.mounted[dir] = m
	}
	rel, err := filepath.Rel(m.path, path)
	switch {
	case err != nil || !filepath.IsLocal(rel):
		return dataRoot{}, errOutsideRoots
	case m.offline:
		return dataRoot{}, errOffline
	case r.roots.inLibrary(filepath.Join(m.real, rel)):
		return dataRoot{}, errPromoted
	}
	return m.dataRoot, nil
}

func nothingIn(dir string) bool {
	f, err := os.Open(dir) //nolint:gosec // a configured mount
	if err != nil {
		return missing(err)
	}
	defer func() { _ = f.Close() }()
	_, err = f.Readdirnames(1)
	return errors.Is(err, io.EOF)
}

// inLibrary reports whether path is in the shared library, by either of its names.
func (r dataRoots) inLibrary(path string) bool {
	return r.shared.path != "" && (within(path, r.shared.path) || within(path, r.shared.real))
}
