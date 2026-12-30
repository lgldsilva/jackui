package downloadpurge

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// removingPrefix starts the name a file has for the instant before it goes.
const removingPrefix = ".jackui-removing-"

// unchanged reports whether both are the same file with the same content, as far
// as the disk tells.
func unchanged(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// unlink removes the file at rel if it is still the one checked. The folder is
// opened first: os.Root follows symlinks inside the root, so one swapped in after
// the check would otherwise lead to another folder's file. The file then takes a
// name nobody else knows and is looked at once more, so what a program puts at rel
// meanwhile is never what goes.
func (p *Purger) unlink(ctx context.Context, root *os.Root, rel string, checked os.FileInfo) error {
	return p.unlinkIf(ctx, place{root, rel, checked}, func() error { return nil })
}

// place is a checked file, named from a folder.
type place struct {
	root    *os.Root
	rel     string
	checked os.FileInfo
}

// unlinkIf is unlink, with a last question when only the removal itself is left: on
// an error the file gets its name back.
func (p *Purger) unlinkIf(ctx context.Context, at place, last func() error) error {
	root, rel, checked := at.root, at.rel, at.checked
	folder, err := root.OpenRoot(filepath.Dir(rel))
	if err != nil {
		return err
	}
	defer func() { _ = folder.Close() }()
	base := filepath.Base(rel)
	if err := stillAt(ctx, folder, base, checked); err != nil {
		return err
	}
	private := removingPrefix + rand.Text()
	if err := folder.Rename(base, private); err != nil {
		return err
	}
	p.renamed()
	if err := stillAt(ctx, folder, private, checked); err != nil {
		return errors.Join(err, putBack(folder, private, base))
	}
	if err := last(); err != nil {
		return errors.Join(err, putBack(folder, private, base))
	}
	if err := removeAt(folder, private, 0); err != nil {
		return errors.Join(err, putBack(folder, private, base))
	}
	return nil
}

func stillAt(ctx context.Context, folder *os.Root, name string, checked os.FileInfo) error {
	info, err := folder.Lstat(name)
	switch {
	case err != nil:
		return err
	case !unchanged(info, checked):
		return errReplaced
	}
	return ctx.Err()
}

// putBack gives a file its name again, never over another file that took it: then
// it stays beside that one, under a name that tells where it is from.
func putBack(folder *os.Root, private, base string) error {
	if err := folder.Link(private, base); err == nil {
		return removeAt(folder, private, 0)
	}
	if _, err := folder.Lstat(base); os.IsNotExist(err) { // no hard links on this disk
		return folder.Rename(private, base)
	}
	other := base + ".kept-" + rand.Text()[:8]
	if err := folder.Rename(private, other); err != nil {
		return err
	}
	return fmt.Errorf("its name was taken, it is now %q", other)
}

// removeFolder removes the folder at rel if it is one, and empty. Never anything
// else that took its place: os.Remove tries both.
func removeFolder(root *os.Root, rel string) error {
	parent, err := root.OpenRoot(filepath.Dir(rel))
	if err != nil {
		return err
	}
	defer func() { _ = parent.Close() }()
	return removeAt(parent, filepath.Base(rel), unix.AT_REMOVEDIR)
}

// removeAt is unlinkat: a file without flags, a folder with AT_REMOVEDIR.
func removeAt(folder *os.Root, name string, flags int) error {
	dir, err := folder.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	if err := unix.Unlinkat(int(dir.Fd()), name, flags); err != nil { // #nosec G115 -- a file descriptor fits an int
		return &os.PathError{Op: "unlinkat", Path: name, Err: err}
	}
	return nil
}
