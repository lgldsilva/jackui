package local

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
)

const compareChunk = 1 << 20

// comparedFile is a regular file held open while it is compared, with what it
// was at that moment.
type comparedFile struct {
	*os.File
	abs  string
	info os.FileInfo
}

// openCompared opens a file for comparison, or says why it cannot be: a symlink
// is refused, since what it points to may be the very copy that must stay.
func openCompared(abs string) (*comparedFile, string) {
	st, err := os.Lstat(abs)
	if err != nil || !st.Mode().IsRegular() {
		return nil, refusedNotFile
	}
	if isRemoteFS(abs) {
		return nil, refusedRemote
	}
	// #nosec G304 -- path validated by Browser.ResolvePath (traversal/symlink guard)
	f, err := os.Open(abs)
	if err != nil {
		return nil, refusedUnreadable
	}
	info, err := f.Stat()
	if err != nil || !os.SameFile(st, info) {
		_ = f.Close()
		return nil, refusedChanged
	}
	return &comparedFile{File: f, abs: abs, info: info}, ""
}

// untouched tells whether the path still holds the file that was opened, with
// the size and modification time it had then.
func (f *comparedFile) untouched() bool {
	now, err := os.Lstat(f.abs)
	return err == nil && os.SameFile(now, f.info) &&
		now.Size() == f.info.Size() && now.ModTime().Equal(f.info.ModTime())
}

// sameContent reads both files whole, side by side, up to the first difference.
// It returns "" when they are equal, else the reason to refuse.
func sameContent(ctx context.Context, a, b *comparedFile) string {
	if a.info.Size() != b.info.Size() {
		return refusedDifferent
	}
	// ReadAt, not Read: a is compared with more than one copy.
	ra := io.NewSectionReader(a.File, 0, a.info.Size())
	rb := io.NewSectionReader(b.File, 0, b.info.Size())
	bufA, bufB := make([]byte, compareChunk), make([]byte, compareChunk)
	for left := a.info.Size(); left > 0; {
		if ctx.Err() != nil {
			return refusedCancelled
		}
		n := min(left, compareChunk)
		_, errA := io.ReadFull(ra, bufA[:n])
		_, errB := io.ReadFull(rb, bufB[:n])
		if err := errors.Join(errA, errB); err != nil {
			return refusedUnreadable
		}
		if !bytes.Equal(bufA[:n], bufB[:n]) {
			return refusedDifferent
		}
		left -= n
	}
	return ""
}
