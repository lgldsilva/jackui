package downloadpurge

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/downloads"
)

// Place is what a Rule says about a path.
type Place int

const (
	Denied    Place = iota // the caller may not delete it
	Unmounted              // no mount holds it: there is no rule for it
	Allowed
)

// Rule tells what the caller of one removal may delete for good.
type Rule interface {
	// Refresh reads the caller's permissions again, and reports whether the caller may
	// still remove downloads at all. What RootOf answers must hold from then on for as
	// long as the access policy does not change. Both read the database with ctx.
	Refresh(ctx context.Context) bool
	// RootOf returns, when the caller may delete path, the folder of the mount holding
	// it, below which everything is reached.
	RootOf(ctx context.Context, path string) (root string, where Place)
}

// ruleWait bounds one answer, which takes a few looks at the disk and the database.
const ruleWait = 15 * time.Second

// mountRoot is the folder of a mount files are deleted from.
type mountRoot struct {
	dataRoot
	offline bool // nothing in it when first looked at: a mount that is not there looks the same
}

// rootFor returns the root d's file may be deleted from. For a user that takes the
// caller's rule, whatever the path: the RPC has no caller, and its roots are the
// download folders.
func (r *dataRefs) rootFor(d downloads.Download, f dataFile) (dataRoot, error) {
	if !r.ofUser {
		return r.roots.rootFor(d, f.path)
	}
	mine := r.roots.inDownloads(f.path)
	switch {
	case r.barred:
		return dataRoot{}, errOutsideRoots
	case boundedfs.DriveMounts.Holds(f.path):
		return dataRoot{}, errDrivePath
	case r.roots.inLibrary(f.path):
		return dataRoot{}, errPromoted
	case r.roots.inCache(f.path):
		if !f.cached {
			return dataRoot{}, errOutsideRoots
		}
		return r.roots.cache, nil // nobody browses it: the torrent's layout is the rule
	case mine && !r.roots.inFolderOf(r.folder, f.path):
		return dataRoot{}, errOutsideRoots
	case !mine && (d.CompletionDest == "" || !within(f.path, filepath.Clean(d.CompletionDest))):
		// Data moved elsewhere since (promoted, renamed) is not the worker's to judge.
		return dataRoot{}, errOutsideRoots
	case !mine:
		if err := r.answers(d, f.path); err != nil {
			return dataRoot{}, err
		}
	}
	return r.ruled(f.path, mine)
}

// ruled asks the caller's rule. Only the caller's own download folder may be in no
// mount.
func (r *dataRefs) ruled(path string, mine bool) (dataRoot, error) {
	where, dir := Unmounted, ""
	if r.stuck {
		return dataRoot{}, errOffline
	}
	if r.rule != nil {
		type answer struct {
			dir   string
			where Place
		}
		ctx := r.reads()
		got, err := onDisk(r.roots, path, ruleWait, func(context.Context) (answer, error) {
			dir, where := r.rule.RootOf(ctx, path)
			return answer{dir, where}, nil
		})
		if err != nil && !errors.Is(err, boundedfs.ErrTimeout) {
			return dataRoot{}, err
		}
		if err != nil {
			r.stuck = true // it is still answering, and answers one at a time
			return dataRoot{}, errOffline
		}
		dir, where = got.dir, got.where
	}
	switch {
	case where == Allowed:
		return r.mountedAt(dir, path)
	case where == Unmounted && mine:
		return r.roots.downloads, nil
	}
	return dataRoot{}, errOutsideRoots
}

// answers looks at the mount before anything else does, and only once if it hangs.
func (r *dataRefs) answers(d downloads.Download, path string) error {
	if r.down[placeOf(d)] {
		return errOffline
	}
	_, err := boundedfs.Default.Lstat(path)
	switch {
	case err == nil || missing(err):
		return nil
	case errors.Is(err, os.ErrPermission):
		return err
	}
	r.goneDown(d)
	return errOffline
}

// goneDown stops asking the mount of d's destination.
func (r *dataRefs) goneDown(d downloads.Download) { r.down[placeOf(d)] = true }

func placeOf(d downloads.Download) string {
	if d.DestBase != "" {
		return d.DestBase
	}
	return d.CompletionDest
}

func (r *dataRefs) mountedAt(dir, path string) (dataRoot, error) {
	m, known := r.roots.mounted[dir]
	if !known {
		m = mountRoot{newDataRoot(dir), !r.roots.isLocal(dir) && nothingIn(dir)}
		r.roots.mounted[dir] = m
	}
	rel, err := filepath.Rel(m.path, path)
	switch {
	case err != nil || !filepath.IsLocal(rel):
		return dataRoot{}, errOutsideRoots
	case m.offline:
		return dataRoot{}, errOffline
	}
	return m.dataRoot, nil
}

// protected returns why a user may not delete the file at the real path real,
// whatever name led there: it is everybody's, or the cache's.
func (r *dataRefs) protected(f dataFile, real string) error {
	switch {
	case !r.ofUser:
		return nil
	case r.roots.inLibrary(real):
		return errPromoted
	case !f.cached && r.roots.inCache(real):
		return errOutsideRoots
	}
	if r.roots.shared.path == "" {
		return nil
	}
	info, err := r.roots.stat(r.roots.shared.real)
	if missing(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for dir := filepath.Dir(real); ; dir = filepath.Dir(dir) {
		id, err := r.dirID(dir)
		if err != nil {
			return err
		}
		if id == idOf(info) {
			return errPromoted
		}
		if dir == filepath.Dir(dir) {
			return nil
		}
	}
}

// nothingIn also holds for a mount that does not answer.
func nothingIn(dir string) bool {
	empty, err := boundedfs.Do(boundedfs.DefaultTimeout, func(context.Context) (bool, error) {
		f, err := os.Open(dir) //nolint:gosec // a configured mount
		if err != nil {
			return missing(err), nil
		}
		defer func() { _ = f.Close() }()
		_, err = f.Readdirnames(1)
		return errors.Is(err, io.EOF), nil
	})
	return empty || err != nil
}
