package downloadpurge

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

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
	folder, err := root.OpenRoot(filepath.Dir(rel))
	if err != nil {
		return err
	}
	defer func() { _ = folder.Close() }()
	base := filepath.Base(rel)
	if err := stillAt(ctx, folder, base, checked); err != nil {
		return err
	}
	private := ".jackui-removing-" + rand.Text()
	if err := folder.Rename(base, private); err != nil {
		return err
	}
	p.renamed()
	if err := stillAt(ctx, folder, private, checked); err != nil {
		return errors.Join(err, putBack(folder, private, base))
	}
	if err := folder.Remove(private); err != nil {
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
		return folder.Remove(private)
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
