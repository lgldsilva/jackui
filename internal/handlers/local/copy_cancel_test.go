package local

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/transfer"
)

// canceledAt runs a copy to another disk, canceled while it is reading slow, a pipe.
func canceledAt(t *testing.T, src, dst, slow string) error {
	t.Helper()
	return cancelDuring(t, src, slow, func(stat os.FileInfo, job *transfer.Job) error { return copyNew(src, dst, stat, job) })
}

func cancelDuring(t *testing.T, src, slow string, move func(os.FileInfo, *transfer.Job) error) error {
	t.Helper()
	if err := syscall.Mkfifo(slow, 0o600); err != nil {
		t.Skip("no named pipes here:", err)
	}
	tr := transfer.New(1)
	job := tr.Start("x", "local-move", 1, 0)
	before := make(chan struct{})
	go func() {
		defer close(before)
		w, err := os.OpenFile(slow, os.O_WRONLY, 0)
		if err != nil {
			return
		}
		defer func() { _ = w.Close() }()
		was := job.Snapshot().BytesDone
		_, _ = w.WriteString("first")
		for i := 0; job.Snapshot().BytesDone < was+5 && i < 500; i++ {
			time.Sleep(time.Millisecond)
		}
		tr.Cancel(job.ID(), 0, true)
		// Nobody reads on: this ends in a broken pipe, not in the whole file.
		n, err := w.Write(make([]byte, 4<<20))
		if err == nil {
			t.Errorf("read on after the cancel: %d bytes", n)
		}
	}()
	defer func() { <-before }()
	stat, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	return move(stat, job)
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
	if !errors.Is(err, ErrMoveChangedMeanwhile) {
		t.Errorf("err = %v, want %v", err, ErrMoveChangedMeanwhile)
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
	f := copiedFolder{left: map[string]bool{}}
	if err := errors.Join(f.copy(src, scratch, ".", stat), f.unchanged(scratch)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(scratch, "deleted")); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(src, "changed"), 20)
	if err := f.unchanged(scratch); !errors.Is(err, ErrMoveChangedMeanwhile) {
		t.Errorf("unchanged = %v, want %v", err, ErrMoveChangedMeanwhile)
	}
	if err := f.removeSource(scratch); err == nil || !strings.Contains(err.Error(), "2 file(s)") {
		t.Errorf("err = %v, want 2 files left", err)
	}
	if got := names(t, src); len(got) != 2 || got[0] != "changed" || got[1] != "deleted" {
		t.Errorf("left at the source: %v", got)
	}
}

// After a crash the next try goes on from the copies already made, as long as the
// bytes are still those of the source, and drops what left the source meanwhile.
func TestCopiedFolder_GoesOnFromAnInterruptedCopy(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to")
	write := func(name, text string, at time.Time) {
		t.Helper()
		put(t, name, 0)
		if err := errors.Join(os.WriteFile(name, []byte(text), 0o600), os.Chtimes(name, at, at)); err != nil {
			t.Fatal(err)
		}
	}
	day := time.Now().Add(-24 * time.Hour)
	write(filepath.Join(src, "kept.mkv"), "0123456789", day)
	write(filepath.Join(src, "sub", "fixed.srt"), "old words", day)
	write(filepath.Join(src, "gone", "x"), "x", day)
	write(filepath.Join(src, "extras", "x"), "x", day)
	stat, _ := os.Stat(src)
	scratch := scratchPath(src, dst)
	cut := copiedFolder{left: map[string]bool{}}
	if err := cut.copy(src, scratch, ".", stat); err != nil {
		t.Fatal(err)
	}
	copied, _ := os.Stat(filepath.Join(scratch, "kept.mkv"))
	// The crash came before the copy got its date.
	if err := os.Chtimes(filepath.Join(scratch, "kept.mkv"), time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(src, "sub", "fixed.srt"), "new words", day) // same size and date
	if err := errors.Join(os.RemoveAll(filepath.Join(src, "gone")), os.RemoveAll(filepath.Join(src, "extras"))); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(src, "extras"), "now a file", day)
	if err := copyNew(src, dst, stat, nil); err != nil {
		t.Fatal(err)
	}
	if now, err := os.Stat(filepath.Join(dst, "kept.mkv")); err != nil || !os.SameFile(copied, now) || !now.ModTime().Equal(copied.ModTime()) {
		t.Errorf("the finished copy was made again, or lost its date: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dst, "sub", "fixed.srt")); err != nil || string(got) != "new words" {
		t.Errorf("moved %q, %v", got, err)
	}
	if got := names(t, dst); len(got) != 3 {
		t.Errorf("at the destination: %v", got)
	}
	if got := names(t, dir); len(got) != 1 {
		t.Errorf("left behind: %v", got)
	}
}

// copiedOnce is a folder of two files, copied and checked but not yet moved.
func copiedOnce(t *testing.T) (f *copiedFolder, src, dst string) {
	t.Helper()
	f, src, dst = justCopied(t)
	if err := f.unchanged(dst); err != nil {
		t.Fatal(err)
	}
	return f, src, dst
}

func justCopied(t *testing.T) (f *copiedFolder, src, dst string) {
	t.Helper()
	dir := t.TempDir()
	src, dst = filepath.Join(dir, "show"), filepath.Join(dir, "to")
	put(t, filepath.Join(src, "1.nfo"), 10)
	put(t, filepath.Join(src, "2.mkv"), 10)
	stat, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	if changeTime(stat).IsZero() {
		t.Skip("no change time here")
	}
	f = &copiedFolder{left: map[string]bool{}}
	if err := f.copy(src, dst, ".", stat); err != nil {
		t.Fatal(err)
	}
	return f, src, dst
}

// edit writes other content of the same size and puts the date back.
func edit(t *testing.T, name string) {
	t.Helper()
	info, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.WriteFile(name, []byte("new values"), 0o600), os.Chtimes(name, info.ModTime(), info.ModTime())); err != nil {
		t.Fatal(err)
	}
}

// A file edited after its copy, with its size and date put back, is not deleted:
// neither before the folder is at its destination nor after.
func TestCopiedFolder_SeesAnEditThatKeepsSizeAndDate(t *testing.T) {
	f, src, dst := copiedOnce(t)
	edit(t, filepath.Join(src, "1.nfo"))
	if err := f.unchanged(dst); !errors.Is(err, ErrMoveChangedMeanwhile) {
		t.Errorf("err = %v, want %v", err, ErrMoveChangedMeanwhile)
	}
	if err := f.removeSource(dst); err == nil {
		t.Error("no error, with a file left")
	}
	if got := names(t, src); len(got) != 1 || got[0] != "1.nfo" {
		t.Errorf("left at the source: %v", got)
	}
}

// Nor is one whose copy was replaced at the destination by another of its size.
func TestCopiedFolder_SeesACopyReplacedAtTheDestination(t *testing.T) {
	for _, how := range []string{"edited", "replaced"} {
		f, src, dst := copiedOnce(t)
		name := filepath.Join(dst, "1.nfo")
		if how == "edited" {
			edit(t, name)
		} else {
			put(t, name+".new", 10)
			if err := errors.Join(os.Chtimes(name+".new", f.files[0].put.ModTime(), f.files[0].put.ModTime()), os.Rename(name+".new", name)); err != nil {
				t.Fatal(err)
			}
		}
		if err := f.removeSource(dst); err == nil {
			t.Errorf("%s: no error, with a file left", how)
		}
		if got := names(t, src); len(got) != 1 || got[0] != "1.nfo" {
			t.Errorf("%s: left at the source: %v", how, got)
		}
	}
}

// Another file is no copy of ours even with the same size and dates.
func TestIsCopy_GoesByIdentityOnALocalDisk(t *testing.T) {
	_, src, _ := copiedOnce(t)
	a, err := os.Stat(filepath.Join(src, "1.nfo"))
	if err != nil {
		t.Fatal(err)
	}
	other := struct{ os.FileInfo }{a} // all the same but the identity
	if !isCopy(a, a, false) || isCopy(a, other, false) {
		t.Errorf("itself: %v, another: %v", isCopy(a, a, false), isCopy(a, other, false))
	}
}

// The source goes only once the disk confirmed every folder of the copy, and then
// the name it was given.
func TestCopiedFolder_IsOnTheDiskBeforeTheSourceGoes(t *testing.T) {
	old := syncFolder
	defer func() { syncFolder = old }()
	for _, fails := range []bool{false, true} {
		dir := t.TempDir()
		src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to", "show")
		put(t, filepath.Join(src, "s", "1.mkv"), 10)
		put(t, filepath.Join(dir, "to", "other"), 1)
		scratch := scratchPath(src, dst)
		var synced []string
		syncFolder = func(name string) error {
			if sizeOf(filepath.Join(src, "s", "1.mkv")) != 10 {
				t.Error("the source went before", name)
			}
			synced = append(synced, name)
			if name == filepath.Dir(dst) {
				if sizeOf(filepath.Join(dst, "s", "1.mkv")) != 10 {
					t.Error("confirmed before the folder had its name")
				}
				if fails {
					return syscall.EIO
				}
			}
			return nil
		}
		stat, _ := os.Stat(src)
		err := copyNew(src, dst, stat, nil)
		want := []string{filepath.Join(scratch, "s"), scratch, filepath.Dir(dst)}
		if !slices.Equal(synced, want) {
			t.Errorf("synced %v, want %v", synced, want)
		}
		if !fails {
			if _, there := os.Lstat(src); err != nil || !errors.Is(there, os.ErrNotExist) {
				t.Errorf("err = %v, source: %v", err, there)
			}
			continue
		}
		// The next try finds it at the destination and owes the same confirmation.
		for range 2 {
			if !errors.Is(err, syscall.EIO) || sizeOf(filepath.Join(src, "s", "1.mkv")) != 10 {
				t.Errorf("err = %v, source size = %d", err, sizeOf(filepath.Join(src, "s", "1.mkv")))
			}
			err = copyDirAndRemoveJob(src, dst, stat, nil)
		}
	}
}

// On a remote mount, what an interrupted run copied may be the last copy: nothing of
// it is deleted, whether gone from the source, different there or of another kind,
// and also when the next try fails.
func TestCopiedFolder_KeepsWhatIsLeftOnARemoteMount(t *testing.T) {
	old := statRemoteFS
	defer func() { statRemoteFS = old }()
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to")
	scratch := scratchPath(src, dst)
	write := func(name, text string) {
		t.Helper()
		put(t, name, 0)
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(root string) map[string]string {
		got := map[string]string{}
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				text, _ := os.ReadFile(path) // #nosec G304 G122 -- test folder
				rel, _ := filepath.Rel(root, path)
				got[rel] = string(text)
			}
			return nil
		})
		return got
	}
	write(filepath.Join(scratch, "gone"), "last copy")
	write(filepath.Join(scratch, "film"), "the whole film")
	write(filepath.Join(scratch, "extras", "x"), "in a folder")
	write(filepath.Join(scratch, "sub"), "was a file")
	write(filepath.Join(scratch, ".jackui-00.partial"), "cut off")
	write(filepath.Join(scratch, ".jackui-01.partial", "x"), "a folder")
	write(filepath.Join(src, "film"), "part")
	write(filepath.Join(src, "extras"), "now a file")
	write(filepath.Join(src, "sub", "y"), "now a folder")
	stat, _ := os.Stat(src)

	// Not knowing what kind of disk it is stops the move before it touches anything.
	before := read(dir)
	statRemoteFS = func(string) (bool, error) { return false, syscall.EIO }
	if err := copyNew(src, dst, stat, nil); !errors.Is(err, syscall.EIO) || !maps.Equal(read(dir), before) {
		t.Errorf("err = %v, now %v", err, read(dir))
	}

	statRemoteFS = func(string) (bool, error) { return true, nil }
	want := map[string]string{
		"gone": "last copy", "film": "part", "film.earlier-copy-1": "the whole film",
		"extras": "now a file", filepath.Join("extras.earlier-copy-1", "x"): "in a folder",
		filepath.Join("sub", "y"): "now a folder", "sub.earlier-copy-1": "was a file",
		filepath.Join(".jackui-01.partial", "x"): "a folder",
	}
	if err := os.Symlink("film", filepath.Join(src, "z")); err != nil { // refused, after the rest
		t.Fatal(err)
	}
	if err := copyNew(src, dst, stat, nil); err == nil {
		t.Fatal("moved a link")
	}
	kept := read(scratch)
	delete(kept, ".jackui-00.partial")
	if !maps.Equal(kept, want) {
		t.Errorf("after a try that failed: %v, want %v", kept, want)
	}
	if err := os.Remove(filepath.Join(src, "z")); err != nil {
		t.Fatal(err)
	}
	if err := copyNew(src, dst, stat, nil); err != nil {
		t.Fatal(err)
	}
	if got := read(dir); len(got) != len(want) || !maps.Equal(read(dst), want) {
		t.Errorf("moved %v, want %v", got, want)
	}
}

// Storing the name of a copy may take long. What happens to either side meanwhile
// keeps the source, for a file alone and for one merged into a folder.
func TestCrossCopy_LooksAgainAfterTheDiskConfirmed(t *testing.T) {
	old := syncFolder
	defer func() { syncFolder = old }()
	moves := map[string]func(src, dst string) error{
		"alone": func(src, dst string) error {
			stat, _ := os.Stat(src)
			return copyNew(src, dst, stat, nil)
		},
		"merged": func(src, dst string) error {
			stat, _ := os.Stat(filepath.Dir(src))
			return copyDirAndRemoveJob(filepath.Dir(src), filepath.Dir(dst), stat, nil)
		},
	}
	for name, move := range moves {
		for _, what := range []string{"nothing", "source edited", "copy deleted", "copy edited", "not stored"} {
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "show", "1.nfo"), filepath.Join(dir, "to", "1.nfo")
			put(t, src, 10)
			if err := os.Mkdir(filepath.Dir(dst), 0o755); err != nil {
				t.Fatal(err)
			}
			if changeTime(mustStat(t, src)).IsZero() {
				t.Skip("no change time here")
			}
			syncFolder = func(synced string) error {
				if synced != filepath.Dir(dst) {
					return nil
				}
				switch what {
				case "source edited":
					edit(t, src)
				case "copy deleted":
					return os.Remove(dst)
				case "copy edited":
					edit(t, dst)
				case "not stored":
					return syscall.EIO
				}
				return nil
			}
			err := move(src, dst)
			if what == "nothing" {
				if err != nil || sizeOf(src) >= 0 || sizeOf(dst) != 10 {
					t.Errorf("%s: err = %v, sizes = %d, %d", name, err, sizeOf(src), sizeOf(dst))
				}
			} else if err == nil || errors.Is(err, ErrMoveSourceChanged) || sizeOf(src) != 10 { // that one drops a pending move
				t.Errorf("%s, %s: err = %v, source size = %d", name, what, err, sizeOf(src))
			}
		}
	}
}

// The destination may take long to answer the last look at it. An edit of the source
// meanwhile is not deleted, on any of the three ways to move.
func TestMoves_LookAtTheSourceLast(t *testing.T) {
	old := lookAtCopy
	defer func() { lookAtCopy = old }()
	for _, how := range []string{"file", "folder", "merge"} {
		dir := t.TempDir()
		src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to")
		name := filepath.Join(src, "1.srt")
		put(t, name, 10)
		if changeTime(mustStat(t, name)).IsZero() {
			t.Skip("no change time here")
		}
		lookAtCopy = func(copied string) (os.FileInfo, error) {
			info, err := old(copied)
			edit(t, name)
			return info, err
		}
		var err error
		switch how {
		case "file":
			err = copyNew(name, dst, mustStat(t, name), nil)
		case "folder":
			err = copyNew(src, dst, mustStat(t, src), nil)
		case "merge":
			if err := os.Mkdir(dst, 0o755); err != nil {
				t.Fatal(err)
			}
			err = copyDirAndRemoveJob(src, dst, mustStat(t, src), nil)
		}
		if err == nil || errors.Is(err, ErrMoveSourceChanged) {
			t.Errorf("%s: err = %v", how, err)
		}
		if got, err := os.ReadFile(name); err != nil || string(got) != "new values" { // #nosec G304 -- test folder
			t.Errorf("%s: the edit is lost: %q, %v", how, got, err)
		}
	}
}

// The owner hears of a copy right before it takes its name, once; when that cannot
// be recorded, nothing is moved.
func TestCopyNew_TellsBeforeItTakesTheDestination(t *testing.T) {
	for _, kind := range []string{"file", "folder"} {
		for _, fails := range []bool{false, true} {
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to")
			first := src
			if kind == "folder" {
				first = filepath.Join(src, "1.mkv")
				put(t, filepath.Join(src, "2.mkv"), 10)
			}
			put(t, first, 10)
			job := transfer.New(1).Start("x", "promote", 1, 0)
			told := 0
			job.OnPlace(func() error {
				told++
				if absent(dst) != nil || absent(ScratchOf(src, dst)) == nil || sizeOf(first) != 10 {
					t.Errorf("%s: told at the wrong moment", kind)
				}
				if fails {
					return syscall.EIO
				}
				return nil
			})
			err := copyNew(src, dst, mustStat(t, src), job)
			if told != 1 || fails != errors.Is(err, syscall.EIO) || fails != (absent(dst) == nil) || fails != (sizeOf(first) == 10) {
				t.Errorf("%s, fails = %v: told %d times, err = %v", kind, fails, told, err)
			}
			if got := names(t, dir); len(got) != 1 {
				t.Errorf("%s: left %v", kind, got)
			}
		}
	}
}

// A copy reused after a restart is no more open than its source is by now.
func TestCopiedFolder_ReusesNoWiderPermissions(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to")
	file := filepath.Join(src, "1.nfo")
	put(t, file, 10)
	if err := errors.Join(os.Chmod(src, 0o755), os.Chmod(file, 0o644)); err != nil { // #nosec G302 -- what the test is about
		t.Fatal(err)
	}
	cut := copiedFolder{left: map[string]bool{}}
	if err := cut.copy(src, ScratchOf(src, dst), ".", mustStat(t, src)); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Chmod(src, 0o700), os.Chmod(file, 0o600)); err != nil { // #nosec G302 -- a folder
		t.Fatal(err)
	}
	if err := copyNew(src, dst, mustStat(t, src), nil); err != nil {
		t.Fatal(err)
	}
	if a, b := mustStat(t, dst).Mode().Perm(), mustStat(t, filepath.Join(dst, "1.nfo")).Mode().Perm(); a != 0o700 || b != 0o600 {
		t.Errorf("modes = %v, %v", a, b)
	}
}

// Made more private while the rest was still being copied, a file and its folder do
// not get to the destination as open as they were.
func TestCopiedFolder_FollowsPermissionsTakenMeanwhile(t *testing.T) {
	f, src, dst := justCopied(t)
	for _, name := range []string{src, dst} {
		if err := errors.Join(os.Chmod(name, 0o755), os.Chmod(filepath.Join(name, "1.nfo"), 0o644)); err != nil { // #nosec G302 -- what the test is about
			t.Fatal(err)
		}
	}
	f.files[0].put = mustStat(t, filepath.Join(dst, "1.nfo"))
	if err := errors.Join(os.Chmod(src, 0o700), os.Chmod(filepath.Join(src, "1.nfo"), 0o600)); err != nil { // #nosec G302 -- a folder
		t.Fatal(err)
	}
	if err := errors.Join(f.unchanged(dst), f.removeSource(dst)); err != nil {
		t.Fatal(err)
	}
	if a, b := mustStat(t, dst).Mode().Perm(), mustStat(t, filepath.Join(dst, "1.nfo")).Mode().Perm(); a != 0o700 || b != 0o600 {
		t.Errorf("modes = %v, %v", a, b)
	}
}

// Canceled while the owner records it, a copy does not take its name.
func TestCopyNew_CanceledWhileItIsRecorded(t *testing.T) {
	for _, kind := range []string{"file", "folder"} {
		dir := t.TempDir()
		src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to")
		first := src
		if kind == "folder" {
			first = filepath.Join(src, "1.mkv")
		}
		put(t, first, 10)
		tr := transfer.New(1)
		job := tr.Start("x", "promote", 1, 0)
		job.OnPlace(func() error {
			tr.Cancel(job.ID(), 0, true)
			return nil
		})
		if err := copyNew(src, dst, mustStat(t, src), job); !errors.Is(err, ErrMoveCanceled) || sizeOf(first) != 10 {
			t.Errorf("%s: err = %v, source size = %d", kind, err, sizeOf(first))
		}
		if got := names(t, dir); len(got) != 1 {
			t.Errorf("%s: left %v", kind, got)
		}
	}
}

// Whether a remote copy may be deleted goes by who made it, not by an earlier look
// that did not see it.
func TestCopiedFolder_DiscardsOnARemoteMountOnlyWhatItMade(t *testing.T) {
	old := statRemoteFS
	defer func() { statRemoteFS = old }()
	statRemoteFS = func(string) (bool, error) { return true, nil }
	for _, before := range []bool{true, false} {
		dir := t.TempDir()
		src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to")
		put(t, filepath.Join(src, "a"), 10)
		if err := os.Symlink("a", filepath.Join(src, "z")); err != nil { // refused
			t.Fatal(err)
		}
		if before {
			put(t, filepath.Join(ScratchOf(src, dst), "last"), 10)
		}
		if err := copyNew(src, dst, mustStat(t, src), nil); err == nil {
			t.Fatal("moved a link")
		}
		if kept := absent(ScratchOf(src, dst)) != nil; kept != before {
			t.Errorf("there before = %v, kept = %v", before, kept)
		}
	}
}

func mustStat(t *testing.T, name string) os.FileInfo {
	t.Helper()
	info, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// Canceled while the destination does not answer, a move is canceled, not failed:
// a failed one is tried again after a restart.
func TestCopyNew_CanceledWhileTheDestinationDoesNotAnswer(t *testing.T) {
	old := statRemoteFS
	defer func() { statRemoteFS = old }()
	dir := t.TempDir()
	src := filepath.Join(dir, "film")
	put(t, src, 10)
	tr := transfer.New(1)
	job := tr.Start("x", "local-move", 1, 0)
	statRemoteFS = func(string) (bool, error) {
		tr.Cancel(job.ID(), 0, true)
		return false, syscall.EIO
	}
	if err := copyNew(src, filepath.Join(dir, "to"), mustStat(t, src), job); !errors.Is(err, ErrMoveCanceled) {
		t.Errorf("err = %v, want %v", err, ErrMoveCanceled)
	}
}

// A remote mount that does not know the order to store now is no failure; one that
// fails to store is.
func TestSync_OnARemoteMount(t *testing.T) {
	old := syncFolder
	defer func() { syncFolder = old }()
	for _, c := range []struct {
		err          error
		remote, fine bool
	}{{nil, true, true}, {syscall.EINVAL, true, true}, {syscall.ENOSYS, true, true}, {syscall.EIO, true, false}, {syscall.EINVAL, false, false}} {
		syncFolder = func(string) error { return c.err }
		if err := (crossCopy{remote: c.remote}).sync("x"); (err == nil) != c.fine {
			t.Errorf("%v, remote = %v: %v", c.err, c.remote, err)
		}
	}
}

// The copy is no more open than the process may make it, nor than its source.
func TestCopiedFolder_KeepsPermissions(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to")
	plain := filepath.Join(dir, "plain")
	put(t, filepath.Join(src, "closed", "x"), 1)
	if err := errors.Join(os.Chmod(src, 0o777), os.Mkdir(plain, 0o777), os.Chmod(filepath.Join(src, "closed"), 0o500)); err != nil { // #nosec G302 G301 -- what the test is about
		t.Fatal(err)
	}
	stat, _ := os.Stat(src)
	f := copiedFolder{left: map[string]bool{}}
	if err := errors.Join(f.copy(src, dst, ".", stat), f.unchanged(dst)); err != nil {
		t.Fatal(err)
	}
	mode := func(name string) os.FileMode {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		return info.Mode().Perm()
	}
	if got, want := mode(dst), mode(plain); got != want {
		t.Errorf("mode = %v, want %v", got, want)
	}
	if got := mode(filepath.Join(dst, "closed")); got != 0o500 {
		t.Errorf("closed folder = %v, want 0500", got)
	}
	openFolder(filepath.Join(dst, "closed"))
	openFolder(filepath.Join(src, "closed"))
}

// Nor does a copy changed before the folder had its name pass for the one made.
func TestCopiedFolder_SeesACopyChangedBeforeItShows(t *testing.T) {
	for _, how := range []string{"edited", "cut"} {
		f, _, dst := justCopied(t)
		name := filepath.Join(dst, "1.nfo")
		if how == "edited" {
			edit(t, name)
		} else if err := os.Truncate(name, 3); err != nil {
			t.Fatal(err)
		}
		if err := f.unchanged(dst); !errors.Is(err, ErrMoveChangedMeanwhile) {
			t.Errorf("%s: err = %v, want %v", how, err, ErrMoveChangedMeanwhile)
		}
	}
}

// A resumed merge compared both sides before it began. An edit since then, on
// either side, is neither deleted nor replaced, whatever its size.
func TestCrossCopy_ComparesAgainWhatWasCopiedBefore(t *testing.T) {
	old := syncFolder
	defer func() { syncFolder = old }()
	for _, side := range []string{"show", "to"} {
		for _, text := range []string{"new values", "longer than before"} {
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to")
			for _, at := range []string{src, dst} {
				put(t, filepath.Join(at, "1.srt"), 10)
				put(t, filepath.Join(at, "2.srt"), 10)
			}
			if same, err := Resumable(src, dst); err != nil || !same {
				t.Fatal(same, err)
			}
			edited := filepath.Join(dir, side, "2.srt")
			syncFolder = func(name string) error { // while the first file is stored
				if name != dst {
					return nil
				}
				return os.WriteFile(edited, []byte(text), 0o600)
			}
			if err := copyDirAndRemoveJob(src, dst, mustStat(t, src), nil); !errors.Is(err, ErrMoveDestTaken) {
				t.Errorf("%s: err = %v, want %v", side, err, ErrMoveDestTaken)
			}
			if got, err := os.ReadFile(edited); err != nil || string(got) != text { // #nosec G304 -- test folder
				t.Errorf("%s: the edit is lost: %q, %v", side, got, err)
			}
			if sizeOf(filepath.Join(src, "2.srt")) < 0 || sizeOf(filepath.Join(dst, "2.srt")) < 0 {
				t.Errorf("%s: one side is gone", side)
			}
		}
	}
}

// The same on a remote mount, by size and date, which may be rounded.
func TestIsCopy_OnARemoteMount(t *testing.T) {
	_, src, dst := copiedOnce(t)
	a, err := os.Stat(filepath.Join(src, "1.nfo"))
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dst, "1.nfo")
	for off, want := range map[time.Duration]bool{0: true, time.Second: true, time.Minute: false, -time.Minute: false} {
		if err := os.Chtimes(other, a.ModTime().Add(off), a.ModTime().Add(off)); err != nil {
			t.Fatal(err)
		}
		b, err := os.Stat(other)
		if err != nil {
			t.Fatal(err)
		}
		if got := isCopy(a, b, true); got != want {
			t.Errorf("date off by %v: %v, want %v", off, got, want)
		}
	}
}

// Of two links, one went by other hands and the other was edited: that edit is not
// taken for the trace of a deletion of ours.
func TestCopiedFolder_KeepsAnEditedLinkWhenTheOtherIsGone(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to")
	a, b := filepath.Join(src, "a"), filepath.Join(src, "b")
	put(t, a, 10)
	if err := os.Link(a, b); err != nil {
		t.Skip("no links here:", err)
	}
	stat, _ := os.Stat(src)
	if changeTime(stat).IsZero() {
		t.Skip("no change time here")
	}
	f := copiedFolder{left: map[string]bool{}}
	if err := errors.Join(f.copy(src, dst, ".", stat), f.unchanged(dst), os.Remove(a)); err != nil {
		t.Fatal(err)
	}
	edit(t, b)
	if err := f.removeSource(dst); err == nil || sizeOf(b) != 10 {
		t.Errorf("err = %v, size = %d, want the edit kept", err, sizeOf(b))
	}
}

// mergeCanceledAt merges src into dst, canceled when the copy of slow begins.
func mergeCanceledAt(t *testing.T, src, dst, slow string) error {
	t.Helper()
	put(t, slow, 1<<20)
	tr := transfer.New(1)
	job := tr.Start("x", "local-move", 1, 0)
	whileReading(t, slow, func() error {
		tr.Cancel(job.ID(), 0, true)
		return nil
	})
	return canceled(copyDirAndRemoveJob(src, dst, mustStat(t, src), job))
}

// An empty folder that went counts too: canceling after it would split the merge.
func TestCopy_CancelDoesNotSplitAMergeAfterAnEmptyFolder(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to")
	if err := errors.Join(os.MkdirAll(filepath.Join(src, "a"), 0o755), os.Mkdir(dst, 0o755)); err != nil {
		t.Fatal(err)
	}
	err := mergeCanceledAt(t, src, dst, filepath.Join(src, "b.mkv"))
	if err != nil || len(names(t, dst)) != 2 {
		t.Errorf("err = %v, moved %v", err, names(t, dst))
	}
}

// Merging into a folder that exists deletes each source once it is copied. From the
// first one on a cancel would split the folder, so the move ends.
func TestCopy_CancelDoesNotSplitAMerge(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to")
	put(t, filepath.Join(src, "1.mkv"), 10)
	if err := os.Mkdir(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	err := mergeCanceledAt(t, src, dst, filepath.Join(src, "2.mkv"))
	if err != nil {
		t.Errorf("err = %v, want the move finished", err)
	}
	if got := names(t, dir); len(got) != 1 || len(names(t, dst)) != 2 {
		t.Errorf("left at the source: %v; moved: %v", got, names(t, dst))
	}
}

// Canceled before any source is gone, a merge stops.
func TestCopy_CancelStopsAMergeThatMovedNothing(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to")
	put(t, filepath.Join(src, "2.mkv"), 10)
	if err := os.Mkdir(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	err := cancelDuring(t, src, filepath.Join(src, "1.mkv"), func(stat os.FileInfo, job *transfer.Job) error {
		return canceled(copyDirAndRemoveJob(src, dst, stat, job))
	})
	if !errors.Is(err, ErrMoveCanceled) || len(names(t, src)) != 2 || len(names(t, dst)) != 0 {
		t.Errorf("err = %v, source %v, destination %v", err, names(t, src), names(t, dst))
	}
}

// A canceled copy goes even where its folders are read-only.
func TestDiscard_ReadOnlyFolders(t *testing.T) {
	scratch := filepath.Join(t.TempDir(), "scratch")
	put(t, filepath.Join(scratch, "a", "b", "x"), 1)
	if err := errors.Join(os.Chmod(filepath.Join(scratch, "a", "b"), 0o500), os.Chmod(filepath.Join(scratch, "a"), 0o500)); err != nil {
		t.Fatal(err)
	}
	discard(scratch)
	if _, err := os.Lstat(scratch); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("still there: %v", err)
	}
}

// Two links to one file: deleting the first is no change of the second.
func TestCopyNew_MovesLinkedFiles(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to")
	put(t, filepath.Join(src, "a"), 10)
	if err := os.Link(filepath.Join(src, "a"), filepath.Join(src, "b")); err != nil {
		t.Skip("no links here:", err)
	}
	stat, _ := os.Stat(src)
	if err := copyNew(src, dst, stat, nil); err != nil {
		t.Fatal(err)
	}
	if got := names(t, dst); len(got) != 2 {
		t.Errorf("moved: %v", got)
	}
}

// stepContext calls step each time it is asked whether it is over.
type stepContext struct {
	context.Context
	step func() error
}

func (c stepContext) Err() error { return c.step() }

// A file replaced while it is being compared is not the one that was compared.
func TestCopiedFile_SeesAReplacementDuringTheComparison(t *testing.T) {
	dir := t.TempDir()
	src, dst, edited := filepath.Join(dir, "src"), filepath.Join(dir, "dst"), filepath.Join(dir, "edited")
	put(t, src, 3<<20)
	put(t, dst, 3<<20)
	was, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	// A permission moves the change time alone: the bytes have to be compared.
	if err := os.Chmod(src, 0o640); err != nil {
		t.Fatal(err)
	}
	now, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	if changeTime(now).Equal(changeTime(was)) {
		t.Skip("no change time here")
	}
	c := copiedFile{src: src, was: was}
	if err := c.intact(context.Background(), now, dst); err != nil {
		t.Errorf("same bytes: %v", err)
	}
	if err := errors.Join(os.WriteFile(edited, make([]byte, 3<<20), 0o600), os.Chtimes(edited, was.ModTime(), was.ModTime())); err != nil {
		t.Fatal(err)
	}
	blocks := 0
	replace := stepContext{context.Background(), func() error {
		if blocks++; blocks == 2 {
			return os.Rename(edited, src)
		}
		return nil
	}}
	if err := c.intact(replace, now, dst); !errors.Is(err, ErrMoveChangedMeanwhile) {
		t.Errorf("err = %v, want %v", err, ErrMoveChangedMeanwhile)
	}
}

// A comparison canceled halfway stops reading there.
func TestSameBytes_StopsWhenCanceled(t *testing.T) {
	file := filepath.Join(t.TempDir(), "x")
	put(t, file, 5<<20)
	blocks := 0
	ctx := stepContext{context.Background(), func() error {
		if blocks++; blocks >= 2 {
			return context.Canceled
		}
		return nil
	}}
	if _, err := sameBytes(ctx, file, file); !errors.Is(err, context.Canceled) || blocks != 2 {
		t.Errorf("err = %v after %d blocks, want %v after 2", err, blocks, context.Canceled)
	}
}

// Two names that are one at the destination, as on a disk that ignores case:
// neither is taken for the copy of the other.
func TestCopiedFolder_RefusesTwoItemsWithOneName(t *testing.T) {
	dir := t.TempDir()
	for _, kind := range []string{"file", "folder"} {
		src, to := filepath.Join(dir, kind), filepath.Join(dir, kind+"-to")
		put(t, filepath.Join(src, "x"), 10)
		if kind == "folder" {
			put(t, filepath.Join(src, "d", "x"), 10)
		}
		stat, _ := os.Stat(src)
		f := copiedFolder{left: map[string]bool{}}
		if err := f.copy(src, to, ".", stat); err != nil {
			t.Fatal(err)
		}
		entries, _ := os.ReadDir(src)
		if err := f.copyEntry(src, to, ".", entries[0]); !errors.Is(err, ErrMoveDestTaken) {
			t.Errorf("%s: err = %v, want %v", kind, err, ErrMoveDestTaken)
		}
	}
}

// A source that cannot be deleted is not reported as moved.
func TestCopyNew_SaysWhenTheSourceStays(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root deletes anything")
	}
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "show"), filepath.Join(dir, "to")
	put(t, filepath.Join(src, "1.mkv"), 10)
	if err := os.Chmod(src, 0o500); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(src, 0o700); _ = os.Chmod(dst, 0o700) }()
	stat, _ := os.Stat(src)
	if err := copyNew(src, dst, stat, nil); err == nil || errors.Is(err, ErrMoveCanceled) {
		t.Errorf("err = %v, want one that tells the source stayed", err)
	}
	if a, b := sizeOf(filepath.Join(src, "1.mkv")), sizeOf(filepath.Join(dst, "1.mkv")); a != 10 || b != 10 {
		t.Errorf("sizes = %d, %d", a, b)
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
