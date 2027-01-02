package local

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/lgldsilva/jackui/internal/transfer"
)

// canceledAt runs a copy to another disk, canceled while it is reading slow, a pipe.
func canceledAt(t *testing.T, src, dst, slow string) error {
	t.Helper()
	if err := syscall.Mkfifo(slow, 0o600); err != nil {
		t.Skip("no named pipes here:", err)
	}
	tr := transfer.New(1)
	job := tr.Start("x", "local-move", 1, 0)
	go func() {
		w, err := os.OpenFile(slow, os.O_WRONLY, 0)
		if err != nil {
			return
		}
		_, _ = w.WriteString("first")
		tr.Cancel(job.ID(), 0, true)
		_, _ = w.WriteString("rest")
		_ = w.Close()
	}()
	stat, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	return copyNew(src, dst, stat, job)
}

func put(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
}

func sizeOf(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return -1
	}
	return fi.Size()
}

func names(t *testing.T, dir string) (out []string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestCopy_CancelStopsAFileHalfway(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "film.mkv"), filepath.Join(dir, "to", "film.mkv")
	put(t, filepath.Join(dir, "to", "other"), 1)
	if err := canceledAt(t, src, dst, src); !errors.Is(err, ErrMoveCanceled) {
		t.Fatalf("err = %v, want %v", err, ErrMoveCanceled)
	}
	if sizeOf(src) < 0 {
		t.Error("the source is gone")
	}
	if got := names(t, filepath.Join(dir, "to")); len(got) != 1 {
		t.Errorf("left at the destination: %v", got)
	}
}

// A folder is not left split between both disks: what was copied goes.
func TestCopy_CancelLeavesTheWholeFolderAtTheSource(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to", "show")
	put(t, filepath.Join(src, "a", "1.mkv"), 1<<20)
	put(t, filepath.Join(dir, "to", "other"), 1)
	if err := canceledAt(t, src, dst, filepath.Join(src, "b.mkv")); !errors.Is(err, ErrMoveCanceled) {
		t.Fatalf("err = %v, want %v", err, ErrMoveCanceled)
	}
	if a, b := sizeOf(filepath.Join(src, "a", "1.mkv")), sizeOf(filepath.Join(src, "b.mkv")); a != 1<<20 || b < 0 {
		t.Errorf("source sizes = %d, %d", a, b)
	}
	if got := names(t, filepath.Join(dir, "to")); len(got) != 1 {
		t.Errorf("left at the destination: %v", got)
	}
}

// Undoing takes back only what this copy put there.
func TestCopiedFolder_UndoSparesWhatOthersPutThere(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to")
	put(t, filepath.Join(src, "1.mkv"), 10)
	put(t, filepath.Join(src, "2.mkv"), 10)
	if err := os.Mkdir(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	stat, _ := os.Stat(src)
	f := copiedFolder{crossCopy: crossCopy{}}
	if err := f.copy(src, dst, stat); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dst, "upload.mkv"), 5)
	if err := os.Remove(filepath.Join(dst, "2.mkv")); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dst, "2.mkv"), 7)
	f.undo()
	if got := names(t, dst); len(got) != 2 || sizeOf(filepath.Join(dst, "2.mkv")) != 7 {
		t.Errorf("left at the destination: %v", got)
	}
}

// A source written to while the folder was being copied is not deleted.
func TestCopiedFolder_KeepsASourceThatChanged(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to")
	put(t, filepath.Join(src, "1.mkv"), 10)
	put(t, filepath.Join(src, "2.mkv"), 10)
	if err := os.Mkdir(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	stat, _ := os.Stat(src)
	f := copiedFolder{crossCopy: crossCopy{}}
	if err := f.copy(src, dst, stat); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(src, "2.mkv"), 20)
	if err := f.finish(); !errors.Is(err, ErrMoveSourceChanged) {
		t.Fatalf("err = %v, want %v", err, ErrMoveSourceChanged)
	}
	if a, b := sizeOf(filepath.Join(src, "1.mkv")), sizeOf(filepath.Join(src, "2.mkv")); a != 10 || b != 20 {
		t.Errorf("source sizes = %d, %d", a, b)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("destination kept: %v", err)
	}
}

// A copy that fails halfway leaves the folder whole too. Links are refused.
func TestCopy_FailureLeavesTheWholeFolderAtTheSource(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to")
	put(t, filepath.Join(src, "a", "1.mkv"), 10)
	if err := os.Symlink("a", filepath.Join(src, "z")); err != nil {
		t.Fatal(err)
	}
	stat, _ := os.Stat(src)
	if err := copyNew(src, dst, stat, nil); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("err = %v, want %v", err, os.ErrPermission)
	}
	if sizeOf(filepath.Join(src, "a", "1.mkv")) != 10 {
		t.Error("the source was not left whole")
	}
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("destination kept: %v", err)
	}
}
