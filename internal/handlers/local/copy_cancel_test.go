package local

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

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

// The two sides seen while the last file of a folder is still being copied.
func whileCopying(t *testing.T, src, dst, slow string, do func()) error {
	t.Helper()
	if err := syscall.Mkfifo(slow, 0o600); err != nil {
		t.Skip("no named pipes here:", err)
	}
	old := time.Now().Add(-time.Hour)
	stat, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		w, err := os.OpenFile(slow, os.O_WRONLY, 0)
		if err != nil {
			return
		}
		do()
		_ = w.Close()
		_ = os.Chtimes(slow, old, old)
	}()
	return copyNew(src, dst, stat, nil)
}

// Another move takes a file of the folder to the same place meanwhile: its only
// copy stays.
func TestCopiedFolder_SparesAFileMovedByAnotherMove(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to")
	put(t, filepath.Join(src, "1.mkv"), 10)
	err := whileCopying(t, src, dst, filepath.Join(src, "2.mkv"), func() {
		if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the destination shows before it is complete: %v", err)
		}
		_ = os.Mkdir(dst, 0o755)
		if err := os.Rename(filepath.Join(src, "1.mkv"), filepath.Join(dst, "1.mkv")); err != nil {
			t.Error(err)
		}
	})
	if !errors.Is(err, ErrMoveSourceChanged) {
		t.Errorf("err = %v, want %v", err, ErrMoveSourceChanged)
	}
	if sizeOf(filepath.Join(dst, "1.mkv")) != 10 {
		t.Error("the only copy is gone")
	}
	if got := names(t, dir); len(got) != 2 {
		t.Errorf("left behind: %v", got)
	}
}

// What is deleted at the destination before the source goes keeps its source, and
// so does what changed.
func TestCopiedFolder_DeletesOnlyWhatIsAtTheDestination(t *testing.T) {
	dir := t.TempDir()
	src, scratch := filepath.Join(dir, "show"), filepath.Join(dir, "to")
	for _, name := range []string{"moved", "deleted", "changed"} {
		put(t, filepath.Join(src, name), 10)
	}
	stat, _ := os.Stat(src)
	f := copiedFolder{}
	if err := f.copy(src, scratch, ".", stat); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(scratch, "deleted")); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(src, "changed"), 20)
	if err := f.unchanged(); !errors.Is(err, ErrMoveSourceChanged) {
		t.Errorf("unchanged = %v, want %v", err, ErrMoveSourceChanged)
	}
	f.removeSource(scratch)
	if got := names(t, src); len(got) != 2 || got[0] != "changed" || got[1] != "deleted" {
		t.Errorf("left at the source: %v", got)
	}
}

// After a crash the next try goes on from the copies already made.
func TestCopiedFolder_GoesOnFromAnInterruptedCopy(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to")
	put(t, filepath.Join(src, "1.mkv"), 10)
	put(t, filepath.Join(src, "sub", "2.mkv"), 20)
	stat, _ := os.Stat(src)
	scratch := scratchPath(src, dst)
	cut := copiedFolder{}
	if err := cut.copy(src, scratch, ".", stat); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(filepath.Join(scratch, "sub", "2.mkv"), 3); err != nil {
		t.Fatal(err)
	}
	job := transfer.New(1).Start("x", "local-move", 2, 30)
	if err := copyNew(src, dst, stat, job); err != nil {
		t.Fatal(err)
	}
	if a, b := sizeOf(filepath.Join(dst, "1.mkv")), sizeOf(filepath.Join(dst, "sub", "2.mkv")); a != 10 || b != 20 {
		t.Errorf("moved sizes = %d, %d", a, b)
	}
	if got := names(t, dir); len(got) != 1 {
		t.Errorf("left behind: %v", got)
	}
}

// removeDir never deletes a file that took the folder's name.
func TestRemoveDir_OnlyFolders(t *testing.T) {
	file := filepath.Join(t.TempDir(), "x")
	put(t, file, 1)
	if err := removeDir(file); err == nil || sizeOf(file) != 1 {
		t.Errorf("err = %v, size = %d", err, sizeOf(file))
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
