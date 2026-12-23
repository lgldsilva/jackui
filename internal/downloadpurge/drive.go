package downloadpurge

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/lgldsilva/jackui/internal/boundedfs"
)

// driveRoot is a folder published copies are seeded from: as configured, with its
// symlinks resolved, and which folder it is, when it is there.
type driveRoot struct {
	dataRoot
	id fileID
}

// driveRoots protect the published copies, by whatever name a file is reached.
type driveRoots struct {
	roots   []driveRoot
	folder  func(dir string) (fileID, error)
	unknown error // a root could not be examined: anything could be in it
}

// readDrive looks the roots up again: in the database, which knows them from the
// start, and as the seeding uses them.
func (r *dataRefs) readDrive() error {
	paths, err := r.p.store.DriveSeedPaths(r.reads())
	if err != nil {
		return err
	}
	paths = append(paths, boundedfs.DriveMounts.Roots()...)
	slices.Sort(paths)
	d := driveRoots{folder: r.dirID}
	for _, path := range slices.Compact(paths) {
		if !filepath.IsAbs(path) {
			continue
		}
		root, err := r.driveRootAt(filepath.Clean(path))
		if err != nil {
			d.unknown = fmt.Errorf("%w: %q: %w", errDriveUnknown, path, err)
		}
		d.roots = append(d.roots, root)
	}
	r.drive = d
	return nil
}

func (r *dataRefs) driveRootAt(path string) (driveRoot, error) {
	root := driveRoot{dataRoot: dataRoot{path, path}}
	real, err := r.roots.resolveAny(path)
	if err != nil {
		return root, err
	}
	root.real = real
	info, err := boundedfs.Default.Stat(real)
	switch {
	case missing(err):
		return root, nil
	case err != nil:
		return root, err
	}
	root.id = idOf(info)
	return root, nil
}

// holds returns why the file at path, really at real, may be a published copy.
func (d driveRoots) holds(path, real string) error {
	for _, root := range d.roots {
		if root.contains(path) || root.contains(real) {
			return errDrivePath
		}
	}
	if d.unknown != nil {
		return d.unknown
	}
	if len(d.roots) == 0 {
		return nil
	}
	for dir := filepath.Dir(real); ; dir = filepath.Dir(dir) {
		id, err := d.folder(dir)
		if missing(err) {
			err, id = nil, fileID{}
		}
		if err != nil {
			return err
		}
		if id != (fileID{}) && slices.ContainsFunc(d.roots, func(root driveRoot) bool { return root.id == id }) {
			return errDrivePath
		}
		if dir == filepath.Dir(dir) {
			return nil
		}
	}
}

// resolve is filepath.EvalSymlinks, bounded outside the local roots.
func (r dataRoots) resolve(path string) (string, error) {
	return onDisk(r, path, boundedfs.DefaultTimeout, func(context.Context) (string, error) { return filepath.EvalSymlinks(path) })
}

// resolveAny resolves what there is of path, which may not be there now.
func (r dataRoots) resolveAny(path string) (string, error) {
	rest := ""
	for at := path; ; at = filepath.Dir(at) {
		real, err := r.resolve(at)
		if err == nil {
			return filepath.Join(real, rest), nil
		}
		if !missing(err) || at == filepath.Dir(at) {
			return "", errors.Join(errDriveUnknown, err)
		}
		rest = filepath.Join(filepath.Base(at), rest)
	}
}
