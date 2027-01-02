package local

import (
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"time"
)

// copiedFolder moves a folder to a free place on another filesystem in two steps:
// everything is copied, and only then the source goes. Until the second step the
// source is whole, so a move that is canceled or fails takes its copies back and
// nothing is split.
type copiedFolder struct {
	crossCopy
	files []copiedFile
	dirs  []copiedDir // innermost first
}

type copiedFile struct {
	src, dst string
	was, put os.FileInfo // the source when its copy began; the copy, once made
}

type copiedDir struct{ src, dst string }

// move: dst was just created, empty.
func (f *copiedFolder) move(src, dst string, stat os.FileInfo) error {
	if err := f.copy(src, dst, stat); err != nil {
		f.undo()
		return canceled(err)
	}
	return f.finish()
}

func (f *copiedFolder) copy(src, dst string, stat os.FileInfo) error {
	entries, err := os.ReadDir(src)
	for _, entry := range entries {
		if err == nil {
			err = f.copyEntry(src, dst, entry)
		}
	}
	f.dirs = append(f.dirs, copiedDir{src, dst}) // also when cut off: undo needs it
	if err != nil {
		return err
	}
	_ = os.Chtimes(dst, stat.ModTime(), stat.ModTime())
	return nil
}

func (f *copiedFolder) copyEntry(src, dst string, entry os.DirEntry) error {
	if err := f.job.Context().Err(); err != nil {
		return err
	}
	srcPath, dstPath := filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name())
	info, err := entry.Info()
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fs.ErrPermission // could point anywhere
	}
	if entry.IsDir() {
		if err := os.Mkdir(dstPath, info.Mode()); err != nil {
			return err
		}
		return f.copy(srcPath, dstPath, info)
	}
	if err := f.copyFile(srcPath, dstPath, info); err != nil {
		return err
	}
	put, err := os.Lstat(dstPath)
	if err != nil {
		return err
	}
	f.files = append(f.files, copiedFile{src: srcPath, dst: dstPath, was: info, put: put})
	return nil
}

// finish deletes the source: what was copied, and only while none of it changed.
func (f *copiedFolder) finish() error {
	for _, c := range f.files {
		now, err := os.Lstat(c.src)
		if err == nil && (now.Size() != c.was.Size() || !now.ModTime().Equal(c.was.ModTime())) {
			err = ErrMoveSourceChanged
		}
		if err != nil {
			f.undo()
			return err
		}
	}
	for _, c := range f.files {
		if err := os.Remove(c.src); err != nil {
			return err
		}
	}
	for _, d := range f.dirs {
		if err := removeEmptied(d.src); err != nil {
			return err
		}
	}
	return nil
}

// undo deletes the copies, and the folders that leaves empty. A file someone else
// put there, or changed, stays.
func (f *copiedFolder) undo() {
	kept := 0
	for _, c := range f.files {
		now, err := os.Lstat(c.dst)
		if err != nil || now.Size() != c.put.Size() || now.ModTime().Sub(c.put.ModTime()).Abs() > time.Second || os.Remove(c.dst) != nil {
			kept++
		}
	}
	for _, d := range f.dirs {
		_ = os.Remove(d.dst) // refused when something is in it
	}
	if kept > 0 {
		log.Printf("local: move undone, but %d file(s) stayed at its destination", kept)
	}
}
