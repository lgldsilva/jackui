package local

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// copiedFolder moves a folder to a free place on another filesystem. It is copied
// whole under a name only JackUI uses, next to the destination, and only then
// takes its name there and the source goes. So a move that is canceled or fails
// deletes nothing but that copy, and leaves the folder whole at the source.
type copiedFolder struct {
	crossCopy
	files []copiedFile
	dirs  []copiedDir // innermost first
	// left is what an interrupted run had copied, until this one takes it over.
	// Anything else found in the scratch copy was made by this run.
	left map[string]bool
	// made: this run created the scratch copy, so all of it has a source.
	made bool
}

type copiedFile struct {
	src, rel string
	was      os.FileInfo // the source when its copy began
	put      os.FileInfo // the finished copy
}

type copiedDir struct{ src, rel string }

// move reports whether the folder is at dst. With an error too, part of it could
// not be deleted at the source.
func (f *copiedFolder) move(src, dst string, stat os.FileInfo) (moved bool, err error) {
	if err := absent(dst); err != nil {
		return false, err
	}
	scratch := scratchPath(src, dst)
	if _, busy := scratchInUse.LoadOrStore(scratch, struct{}{}); busy {
		return false, errors.New("source is already moving")
	}
	defer scratchInUse.Delete(scratch)
	if err := f.publish(src, scratch, dst, stat); err != nil {
		if f.remote && !f.made { // may hold what left the source, see dropLeft
			log.Printf("local: the unfinished copy of an interrupted move stays, for the next try")
		} else {
			discard(scratch)
		}
		return false, err
	}
	// From here on a power cut finds the folder at its destination, whole.
	if err := f.sync(filepath.Dir(dst)); err != nil {
		return true, fmt.Errorf("the folder was copied, and is still at the source too: %w", err)
	}
	return true, f.removeSource(dst)
}

func (f *copiedFolder) publish(src, scratch, dst string, stat os.FileInfo) error {
	if err := f.findLeft(scratch); err != nil {
		return err
	}
	if err := f.copy(src, scratch, ".", stat); err != nil {
		return err
	}
	if err := f.dropLeft(); err != nil {
		return err
	}
	if err := f.unchanged(scratch); err != nil {
		return err
	}
	if err := f.placing(); err != nil {
		return err
	}
	return renameNew(scratch, dst)
}

// dropLeft deletes what an interrupted run copied and is no longer at the source.
// A move deletes nothing there before its copy is safe at the destination, so that
// was someone else's choice. A remote mount cannot promise that, so there it is
// kept, except a file that was not finished.
func (f *copiedFolder) dropLeft() error {
	for path := range f.left {
		if f.remote {
			if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || !isScratch(path) {
				continue
			}
		}
		if err := os.RemoveAll(path); err != nil {
			return err
		}
	}
	return nil
}

func (f *copiedFolder) findLeft(scratch string) error {
	f.left = map[string]bool{}
	err := filepath.WalkDir(scratch, func(path string, _ fs.DirEntry, err error) error {
		if err == nil {
			openFolder(path)
			f.left[path] = true
		}
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// takeOver makes way for a copy at path: it is free, or holds what the
// interrupted run left there, which is now this run's. Two names of the source
// that are one at the destination (upper and lower case) are refused.
func (f *copiedFolder) takeOver(path string) (there os.FileInfo, err error) {
	there, err = os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err == nil && !f.left[path] {
		err = fmt.Errorf("%w: two items of the folder have the same name there", ErrMoveDestTaken)
	}
	delete(f.left, path)
	return there, err
}

// replace makes way for another version of what an interrupted run copied. On a
// remote mount the earlier one may be the last copy of its content (see dropLeft):
// it gets another name and goes along.
func (f *copiedFolder) replace(path string) error {
	if !f.remote {
		return os.RemoveAll(path)
	}
	for n := 1; ; n++ {
		aside := fmt.Sprintf("%s.earlier-copy-%d", path, n)
		err := absent(aside)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		return os.Rename(path, aside)
	}
}

// copy makes dir, a folder of the scratch copy, of src.
func (f *copiedFolder) copy(src, dir, rel string, stat os.FileInfo) error {
	there, err := f.takeOver(dir)
	if err == nil && there != nil && !there.IsDir() {
		err, there = f.replace(dir), nil
	}
	if err == nil && there == nil {
		err = os.Mkdir(dir, stat.Mode()|0o700)
		f.made = f.made || err == nil && rel == "."
	} else if err == nil {
		_, err = restrictMode(dir, stat.Mode()|0o700)
	}
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := f.copyEntry(src, dir, rel, entry); err != nil {
			return err
		}
	}
	f.dirs = append(f.dirs, copiedDir{src: src, rel: rel})
	if err := f.sync(dir); err != nil {
		return err
	}
	_ = os.Chtimes(dir, stat.ModTime(), stat.ModTime())
	return nil
}

func (f *copiedFolder) copyEntry(src, dir, rel string, entry os.DirEntry) error {
	if err := f.job.Context().Err(); err != nil {
		return err
	}
	from, to, rel := filepath.Join(src, entry.Name()), filepath.Join(dir, entry.Name()), filepath.Join(rel, entry.Name())
	info, err := entry.Info()
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fs.ErrPermission // could point anywhere
	}
	if entry.IsDir() {
		return f.copy(from, to, rel, info)
	}
	if err := f.copyFileTo(from, to, info); err != nil {
		return err
	}
	// From here on it has to stay what it is now.
	put, err := os.Lstat(to)
	if err != nil {
		return err
	}
	f.files = append(f.files, copiedFile{src: from, rel: rel, was: info, put: put})
	return nil
}

// copyFileTo copies a file to its place in the scratch copy, or keeps the same one
// that an interrupted run left there.
func (f *copiedFolder) copyFileTo(from, to string, info os.FileInfo) error {
	there, err := f.takeOver(to)
	if err != nil {
		return err
	}
	if there == nil {
		return f.copyTo(from, to, info, placeFile)
	}
	if there.Mode().IsRegular() && info.Mode().IsRegular() && there.Size() == info.Size() {
		same, err := f.reuse(from, to, info, there)
		if err != nil || same {
			return err
		}
	}
	if err := f.replace(to); err != nil {
		return err
	}
	if there.IsDir() {
		maps.DeleteFunc(f.left, func(path string, _ bool) bool { return isUnder(path, to) })
	}
	return f.copyTo(from, to, info, placeFile)
}

// reuse keeps the finished copy at to, there, when it has the bytes of its source.
func (f *copiedFolder) reuse(from, to string, info, there os.FileInfo) (same bool, err error) {
	same, err = sameBytes(f.job.Context(), from, to)
	if err != nil || !same {
		return false, err
	}
	now, err := os.Lstat(to)
	if err != nil {
		return false, err
	}
	if !isCopy(there, now, f.remote) {
		return false, ErrMoveChangedMeanwhile // read one file, and another has its name
	}
	if _, err := restrictMode(to, info.Mode()); err != nil { // more private by now
		return false, err
	}
	_ = os.Chtimes(to, info.ModTime(), info.ModTime()) // may have been cut off before it
	f.job.AddSkipped(info.Size())
	f.job.FileDone()
	return true, nil
}

func isUnder(path, dir string) bool {
	return strings.HasPrefix(path, dir+string(filepath.Separator))
}

// unchanged: nothing copied to dir was written to, or moved away, since. What may
// take long is done here, while nobody but this move can reach the copy. Each file
// is left with its latest state, which the quick look before its deletion expects.
func (f *copiedFolder) unchanged(dir string) error {
	for i, c := range f.files {
		now, err := os.Lstat(c.src)
		if errors.Is(err, fs.ErrNotExist) {
			return ErrMoveChangedMeanwhile
		}
		if err == nil {
			err = c.intact(f.job.Context(), now, filepath.Join(dir, c.rel))
		}
		if err != nil {
			return err
		}
		there, err := os.Lstat(filepath.Join(dir, c.rel))
		if err != nil {
			return err
		}
		if !isCopy(c.put, there, f.remote) || there.Size() != now.Size() {
			return ErrMoveChangedMeanwhile
		}
		// The source may have been made more private since its copy.
		if f.files[i].put, err = restrictMode(filepath.Join(dir, c.rel), now.Mode()); err != nil {
			return err
		}
		f.files[i].was = now
	}
	return f.restrictFolders(dir)
}

// restrictFolders gives the folders of the copy no more than their source allows:
// while it was made, its owner could write everywhere.
func (f *copiedFolder) restrictFolders(dir string) error {
	for _, d := range f.dirs {
		now, err := os.Lstat(d.src)
		if errors.Is(err, fs.ErrNotExist) {
			return ErrMoveChangedMeanwhile
		}
		if err == nil {
			_, err = restrictMode(filepath.Join(dir, d.rel), now.Mode())
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// intact is nil while the source, now, still is what was copied to dst. A program
// can change a file and put its date back; the disk's own change time shows that.
// It also moves for less, such as a permission, so then the bytes decide.
func (c copiedFile) intact(ctx context.Context, now os.FileInfo, dst string) error {
	if sameState(c.was, now) {
		return nil
	}
	if now.Size() != c.was.Size() || !now.ModTime().Equal(c.was.ModTime()) {
		return ErrMoveChangedMeanwhile
	}
	same, err := sameBytes(ctx, c.src, dst)
	if err != nil {
		return err
	}
	// Reading takes long, and goes on in the old file when another took its name.
	after, err := os.Lstat(c.src)
	if err != nil {
		return err
	}
	if !same || !sameState(now, after) {
		return ErrMoveChangedMeanwhile
	}
	return nil
}

func sameState(a, b os.FileInfo) bool {
	return a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && changeTime(a).Equal(changeTime(b))
}

// removeSource deletes what was moved, each file right after a look at both sides
// and with nothing slow in between. One that changed just now, or whose copy is not
// at the destination any more, stays and is an error.
func (f *copiedFolder) removeSource(dst string) error {
	kept := 0
	var last error
	for i, c := range f.files {
		removed, err := c.removeSource(filepath.Join(dst, c.rel), f.remote)
		if err != nil {
			kept, last = kept+1, err
		} else if removed && linked(c.was) {
			refreshLinks(c.was, f.files[i+1:])
		}
	}
	if kept > 0 {
		return fmt.Errorf("the folder was copied, but %d file(s) stayed at the source: %v", kept, last)
	}
	for _, dir := range f.dirs {
		if err := removeEmptied(dir.src); err != nil {
			return err
		}
	}
	return nil
}

// removeSource reports whether it deleted the file, rather than found it gone.
func (c copiedFile) removeSource(to string, remote bool) (removed bool, err error) {
	if absent(c.src) == nil {
		return false, nil
	}
	there, err := lookAtCopy(to)
	if err != nil {
		return false, err
	}
	now, err := os.Lstat(c.src) // last: the destination may take long to answer
	if err != nil {
		return false, err
	}
	if !sameState(c.was, now) || !isCopy(c.put, there, remote) {
		return false, ErrMoveChangedMeanwhile
	}
	err = removeFile(c.src)
	return err == nil, err
}

// isCopy: there still is the copy this move made. A remote mount gives a file no
// lasting identity, and may round its date once it is uploaded.
func isCopy(put, there os.FileInfo, remote bool) bool {
	if remote {
		return there.Mode().IsRegular() == put.Mode().IsRegular() && there.Size() == put.Size() &&
			there.ModTime().Sub(put.ModTime()).Abs() <= 2*time.Second
	}
	return os.SameFile(put, there) && sameState(put, there)
}

// refreshLinks: deleting one name of a file moves the change time of its others,
// which is no change of theirs.
func refreshLinks(gone os.FileInfo, files []copiedFile) {
	for i, c := range files {
		if !os.SameFile(gone, c.was) {
			continue
		}
		now, err := os.Lstat(c.src)
		if err == nil && os.SameFile(now, c.was) && now.Size() == c.was.Size() && now.ModTime().Equal(c.was.ModTime()) {
			files[i].was = now
		}
	}
}

// discard deletes the scratch copy, read-only folders included.
func discard(scratch string) {
	_ = filepath.WalkDir(scratch, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			openFolder(path)
		}
		return nil
	})
	if err := os.RemoveAll(scratch); err != nil {
		log.Printf("local: unfinished copy not deleted: %v", err)
	}
}

// openFolder lets this process change a folder of its own scratch copy.
func openFolder(dir string) {
	if info, err := os.Lstat(dir); err == nil && info.IsDir() && info.Mode()&0o700 != 0o700 {
		_ = os.Chmod(dir, info.Mode()|0o700) // #nosec G302 -- a folder, and only its owner gains access
	}
}
