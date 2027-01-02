package local

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/lgldsilva/jackui/internal/transfer"
)

// crossCopy moves across filesystems by copying and removing the source.
// before holds the files that were already at the destination when the move
// started: what an interrupted run left, and the only ones it may take as
// copied. Anything that shows up later belongs to someone else.
type crossCopy struct {
	job    *transfer.Job
	before map[string]bool
	// begun: a source is gone already, so canceling now would split the move
	// between both disks. It goes on to the end.
	begun *bool
	// remote: the destination is a mount that gives a file no lasting identity and
	// may not say when it is stored.
	remote bool
}

func (c crossCopy) context() context.Context {
	if c.begun != nil && *c.begun {
		return context.Background()
	}
	return c.job.Context()
}

// removeSource deletes src, which was copied to dst, once the name of that is
// stored. Waiting for it may take long, so both are looked at again after it: src
// has to be as it was before its copy, and dst that copy.
func (c crossCopy) removeSource(src, dst string, was, put os.FileInfo) error {
	if err := c.sync(filepath.Dir(dst)); err != nil {
		return err
	}
	there, err := lookAtCopy(dst)
	if err != nil {
		return err
	}
	now, err := os.Stat(src) // last: the destination may take long to answer
	if err != nil {
		return err
	}
	if !sameState(was, now) || !isCopy(put, there, c.remote) || put.Size() != was.Size() {
		return ErrMoveChangedMeanwhile
	}
	c.begin()
	return removeFile(src)
}

func (c crossCopy) begin() {
	if c.begun != nil {
		*c.begun = true
	}
}

func newCrossCopy(dst string, job *transfer.Job) (crossCopy, error) {
	before := map[string]bool{}
	remote, err := onRemote(dst)
	if err != nil {
		return crossCopy{}, err
	}
	err = filepath.WalkDir(dst, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			before[path] = true
		}
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return crossCopy{job: job, before: before, begun: new(bool), remote: remote}, err
}

func copyFileAndRemove(src, dst string, stat os.FileInfo) error {
	return copyFileAndRemoveJob(src, dst, stat, nil)
}

func copyFileAndRemoveJob(src, dst string, stat os.FileInfo, job *transfer.Job) error {
	c, err := newCrossCopy(dst, job)
	if err != nil {
		return err
	}
	return c.file(src, dst, stat)
}

func copyDirAndRemove(src, dst string, stat os.FileInfo) error {
	return copyDirAndRemoveJob(src, dst, stat, nil)
}

func copyDirAndRemoveJob(src, dst string, stat os.FileInfo, job *transfer.Job) error {
	c, err := newCrossCopy(dst, job)
	if err != nil {
		return err
	}
	return c.dir(src, dst, stat)
}

func (c crossCopy) file(src, dst string, stat os.FileInfo) error {
	was, err := os.Stat(src)
	if err != nil {
		return err
	}
	if c.before[dst] {
		put, err := c.copiedBefore(src, dst, was)
		if err != nil {
			return err
		}
		c.job.AddSkipped(was.Size())
		c.job.FileDone()
		return c.removeSource(src, dst, was, put)
	}
	if err := c.copyFile(src, dst, stat); err != nil {
		return err
	}
	put, err := os.Lstat(dst)
	if err != nil {
		return err
	}
	return c.removeSource(src, dst, was, put)
}

// dropFirstName finishes what placeFile began when it was cut off between giving
// the copy its name and taking away the one it was written under.
func dropFirstName(src, dst string) {
	scratch := scratchPath(src, dst)
	first, err := os.Lstat(scratch)
	if err != nil || !first.Mode().IsRegular() {
		return
	}
	if second, err := os.Lstat(dst); err == nil && os.SameFile(first, second) {
		_ = os.Remove(scratch)
	}
}

// copiedBefore is what an earlier run copied to dst. The caller compared the two
// sides before the move began, but that may be long ago: the bytes are compared
// again here, and what differs is neither replaced nor taken for the copy.
func (c crossCopy) copiedBefore(src, dst string, was os.FileInfo) (os.FileInfo, error) {
	put, err := os.Lstat(dst)
	if err != nil {
		return nil, err
	}
	same := put.Mode().IsRegular() && put.Size() == was.Size()
	if same {
		same, err = sameBytes(c.context(), src, dst)
	}
	if err == nil && !same {
		err = ErrMoveDestTaken
	}
	return put, err
}

// copyFile copies src to a free dst and leaves src alone.
func (c crossCopy) copyFile(src, dst string, stat os.FileInfo) error {
	if err := absent(dst); err != nil {
		return err
	}
	return c.copyTo(src, dst, stat, placeFile)
}

// placing tells the owner that the copy is about to take its name, which may wait
// for a database: the last moment to cancel is after it.
func (c crossCopy) placing() error {
	if err := c.job.Placing(); err != nil {
		return err
	}
	return c.job.Context().Err()
}

// copyFirst is copyFile for the one file of a move: it gets the destination as
// soon as it has its name.
func (c crossCopy) copyFirst(src, dst string, stat os.FileInfo) error {
	if err := absent(dst); err != nil {
		return err
	}
	return c.copyTo(src, dst, stat, func(partial, dst string) error {
		if err := c.placing(); err != nil {
			return err
		}
		return placeFile(partial, dst)
	})
}

func (c crossCopy) copyTo(src, dst string, stat os.FileInfo, place func(partial, dst string) error) error {
	// Atomic copy: write to a scratch file, fsync, close, THEN give it the final
	// name. A kill -9 / power loss mid-copy can only ever leave the scratch file,
	// never a truncated dst that a later same-size resume check could pass off as
	// "already copied" while the source is deleted.
	partial := scratchPath(src, dst)
	if _, busy := scratchInUse.LoadOrStore(partial, struct{}{}); busy {
		return errors.New("source is already moving")
	}
	defer scratchInUse.Delete(partial)
	if err := c.writeScratch(src, partial, stat); err != nil {
		return err
	}
	if err := c.context().Err(); err != nil { // canceled while it was flushed
		_ = os.Remove(partial)
		return err
	}
	// The scratch file lives in dst's directory: always the same filesystem.
	if err := place(partial, dst); err != nil {
		_ = os.Remove(partial)
		return err
	}
	// Preserve the original mtime: this fallback (rclone/GDrive, another disk)
	// would otherwise stamp "now", breaking date sort and mtime-based scans.
	_ = os.Chtimes(dst, stat.ModTime(), stat.ModTime())
	c.job.FileDone()
	return nil
}

var scratchInUse sync.Map

// scratchPath names the scratch file of one copy, next to dst. The name depends
// on both paths: no other copy and no file of a user has it, and what a crash left
// is found by the next try.
func scratchPath(src, dst string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(src) + "\x00" + filepath.Clean(dst)))
	return filepath.Join(filepath.Dir(dst), fmt.Sprintf(".jackui-%x.partial", sum[:16]))
}

// ScratchOf is where a move from src to dst keeps its copy until that is complete.
func ScratchOf(src, dst string) string { return scratchPath(src, dst) }

func isScratch(path string) bool {
	name := filepath.Base(path)
	return strings.HasPrefix(name, ".jackui-") && strings.HasSuffix(name, ".partial")
}

// absent is nil when nothing has the name yet.
func absent(dst string) error {
	_, err := os.Lstat(dst)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	}
	return &os.PathError{Op: "copy", Path: dst, Err: os.ErrExist}
}

// lookAtCopy is the last look at a copy before its source goes. A variable so a test
// can have a destination that takes long to answer.
var lookAtCopy = os.Lstat

// openSource opens a file to copy. A variable so a test can act while it is read.
var openSource = func(name string) (io.ReadCloser, error) {
	// #nosec G304 -- path validated by Browser.ResolvePath (traversal/symlink guard) or derived from internal hash/config
	return os.Open(name)
}

// writeScratch copies src into partial and makes it durable; nothing is left
// behind on failure.
func (c crossCopy) writeScratch(src, partial string, stat os.FileInfo) error {
	// #nosec G304 -- path validated by Browser.ResolvePath (traversal/symlink guard) or derived from internal hash/config
	in, err := openSource(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	// Left by the same copy, cut off before: unlinked, never written through.
	if err := os.Remove(partial); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// #nosec G304 -- path validated by Browser.ResolvePath (traversal/symlink guard) or derived from internal hash/config
	out, err := os.OpenFile(partial, os.O_CREATE|os.O_EXCL|os.O_WRONLY, stat.Mode())
	if err != nil {
		return err
	}
	_, err = io.Copy(out, transfer.ProgressReaderCtx(c.context(), in, c.job.AddBytesFunc()))
	if err == nil {
		// Flush BEFORE the rename: once dst exists under its final name the
		// source is about to go away, so every byte must already be durable.
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(partial)
	}
	return err
}

// placeFile gives the finished scratch file its name without replacing what
// reached that name while the copy ran (an upload, another move). A hard link
// refuses that atomically; filesystems without links (rclone, SMB) get a look
// and then the rename.
func placeFile(partial, dst string) error {
	err := os.Link(partial, dst)
	if err == nil {
		_ = os.Remove(partial)
		return nil
	}
	if errors.Is(err, os.ErrExist) {
		return err
	}
	if err := absent(dst); err != nil {
		return err
	}
	return os.Rename(partial, dst)
}

func (c crossCopy) dir(src, dst string, stat os.FileInfo) error {
	if err := os.MkdirAll(dst, stat.Mode()); err != nil {
		return err
	}
	if err := c.sync(filepath.Dir(dst)); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := c.context().Err(); err != nil {
			return err
		}
		if err := c.entry(src, dst, entry); err != nil {
			return err
		}
	}
	// Preserve the directory's mtime too (see file).
	_ = os.Chtimes(dst, stat.ModTime(), stat.ModTime())
	c.begin()
	return removeEmptied(src)
}

// removeEmptied removes a folder whose entries were all moved. What reached it
// meanwhile (a download that finished there) was never copied, so it stays.
func removeEmptied(dir string) error {
	err := removeDir(dir)
	if errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, fs.ErrExist) {
		log.Printf("local: folder kept after its move: new files arrived in it")
		return nil
	}
	return err
}

// entry moves one directory entry of src into dst. Symlinks are refused: they
// could point anywhere.
func (c crossCopy) entry(src, dst string, entry os.DirEntry) error {
	srcPath := filepath.Join(src, entry.Name())
	dstPath := filepath.Join(dst, entry.Name())
	info, err := entry.Info()
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fs.ErrPermission
	}
	if entry.IsDir() {
		return c.dir(srcPath, dstPath, info)
	}
	return c.file(srcPath, dstPath, info)
}
