package local

import (
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
)

// copiedFolder moves a folder to a free place on another filesystem. It is copied
// whole under a name only JackUI uses, next to the destination, and only then
// takes its name there and the source goes. So a move that is canceled or fails
// deletes nothing but that copy, and leaves the folder whole at the source.
type copiedFolder struct {
	crossCopy
	files []copiedFile
	dirs  []string // of the source, innermost first
}

type copiedFile struct {
	src, rel string
	was      os.FileInfo // the source when its copy began
}

func (f *copiedFolder) move(src, dst string, stat os.FileInfo) error {
	if err := absent(dst); err != nil {
		return err
	}
	scratch := scratchPath(src, dst)
	if _, busy := scratchInUse.LoadOrStore(scratch, struct{}{}); busy {
		return errors.New("source is already moving")
	}
	defer scratchInUse.Delete(scratch)
	err := f.copy(src, scratch, ".", stat)
	if err == nil {
		err = f.unchanged()
	}
	if err == nil {
		err = f.job.Context().Err() // the last moment to cancel
	}
	if err == nil {
		err = renameNew(scratch, dst)
	}
	if err != nil {
		if gone := os.RemoveAll(scratch); gone != nil {
			log.Printf("local: unfinished copy not deleted: %v", gone)
		}
		return err
	}
	f.removeSource(dst)
	return nil
}

// copy makes dir, a folder of the scratch copy, of src. What an interrupted run
// already copied there is kept.
func (f *copiedFolder) copy(src, dir, rel string, stat os.FileInfo) error {
	if there, err := os.Lstat(dir); err == nil && !there.IsDir() {
		if err := os.Remove(dir); err != nil {
			return err
		}
	}
	if err := os.Mkdir(dir, stat.Mode()|0o700); err != nil && !errors.Is(err, fs.ErrExist) {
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
	f.dirs = append(f.dirs, src)
	_ = os.Chmod(dir, stat.Mode())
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
	f.files = append(f.files, copiedFile{src: from, rel: rel, was: info})
	if there, err := os.Lstat(to); err == nil {
		if sameFile(there, info) {
			f.job.AddSkipped(info.Size())
			f.job.FileDone()
			return nil
		}
		if err := os.RemoveAll(to); err != nil {
			return err
		}
	}
	return f.copyTo(from, to, info, placeFile)
}

// sameFile goes by size and date, which a copy keeps: remote mounts have no
// lasting identity for a file.
func sameFile(a, b os.FileInfo) bool {
	return a.Mode().IsRegular() && b.Mode().IsRegular() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// unchanged: nothing copied was written to, or moved away, since its copy began.
func (f *copiedFolder) unchanged() error {
	for _, c := range f.files {
		if now, err := os.Lstat(c.src); err != nil || now.Size() != c.was.Size() || !now.ModTime().Equal(c.was.ModTime()) {
			return ErrMoveSourceChanged
		}
	}
	return nil
}

// removeSource deletes what was moved. A file that changed just now, or whose copy
// is no longer at the destination, stays, and so does its folder.
func (f *copiedFolder) removeSource(dst string) {
	kept := 0
	for _, c := range f.files {
		now, err := os.Lstat(c.src)
		there, gone := os.Lstat(filepath.Join(dst, c.rel))
		if err != nil || gone != nil || now.Size() != c.was.Size() || !now.ModTime().Equal(c.was.ModTime()) ||
			there.Size() != c.was.Size() || os.Remove(c.src) != nil {
			kept++
		}
	}
	for _, dir := range f.dirs {
		if err := removeDir(dir); err != nil && kept == 0 {
			log.Printf("local: folder kept after its move: %v", err)
		}
	}
	if kept > 0 {
		log.Printf("local: moved, but %d file(s) stayed at the source: changed meanwhile, or not deletable", kept)
	}
}
