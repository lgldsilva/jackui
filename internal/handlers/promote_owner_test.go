package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	lh "github.com/lgldsilva/jackui/internal/handlers/local"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// folderMove is a pending move of a folder with two episodes, which the entry says
// began as set by change.
func folderMove(t *testing.T, change func(*promotePayload)) pendingMove {
	t.Helper()
	m := newPendingMove(t)
	writeFile(t, filepath.Join(m.src, "1.mkv"), []byte("one"))
	writeFile(t, filepath.Join(m.src, "2.mkv"), []byte("two"))
	list, err := m.pending.List(context.Background())
	if err != nil || len(list) != 1 {
		t.Fatal(len(list), err)
	}
	pl := decodePromote(list[0])
	pl.Staged = true
	change(&pl)
	raw, _ := json.Marshal(pl)
	if err := m.pending.SetPayload(context.Background(), list[0].ID, string(raw)); err != nil {
		t.Fatal(err)
	}
	return m
}

func text(t *testing.T, path string) string {
	t.Helper()
	got, err := os.ReadFile(path) // #nosec G304 -- test folder
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(got)
}

// A restart cut the copy off before the folder had its name at the destination. One
// of that name there by now is someone else's: the two are not mixed.
func Test_ReconcilePromote_NeverJoinsAnotherFolder(t *testing.T) {
	for name, c := range map[string]struct{ published, scratch bool }{
		"before the copy": {false, false}, "copying": {false, true}, "about to take its name": {true, true},
	} {
		t.Run(name, func(t *testing.T) {
			m := folderMove(t, func(pl *promotePayload) { pl.Published = c.published })
			if c.scratch {
				writeFile(t, filepath.Join(lh.ScratchOf(m.src, m.dst), "1.mkv"), []byte("one"))
			}
			writeFile(t, filepath.Join(m.dst, "theirs.mkv"), []byte(theirContent))
			if hasPendingPromoteIntent(m.pending, m.src, m.dst) {
				t.Error("the entry claims a folder it did not make")
			}
			m.resume(t, true)
			if entries, err := os.ReadDir(m.dst); err != nil || len(entries) != 1 {
				t.Errorf("their folder holds %v, %v", entries, err)
			}
			if a, b := text(t, filepath.Join(m.src, "1.mkv")), text(t, filepath.Join(m.src, "2.mkv")); a != "one" || b != "two" {
				t.Errorf("source = %q, %q", a, b)
			}
		})
	}
}

// Cut off later, while the source was going away, it is finished.
func Test_ReconcilePromote_FinishesItsOwnFolder(t *testing.T) {
	m := folderMove(t, func(pl *promotePayload) { pl.Published = true })
	writeFile(t, filepath.Join(m.dst, "1.mkv"), []byte("one"))
	writeFile(t, filepath.Join(m.dst, "2.mkv"), []byte("two"))
	if err := os.Remove(filepath.Join(m.src, "1.mkv")); err != nil {
		t.Fatal(err)
	}
	m.resume(t, true)
	if _, err := os.Stat(m.src); !os.IsNotExist(err) || m.kept(t) != 0 {
		t.Errorf("source: %v, entries: %d", err, m.kept(t))
	}
	if a, b := text(t, filepath.Join(m.dst, "1.mkv")), text(t, filepath.Join(m.dst, "2.mkv")); a != "one" || b != "two" {
		t.Errorf("destination = %q, %q", a, b)
	}
}

// The disk does not say whether the copy still has its other name: the entry stays,
// and the next start finishes the move.
func Test_ReconcilePromote_KeepsAnEntryWhoseCopyItCannotLookFor(t *testing.T) {
	m := folderMove(t, func(pl *promotePayload) { pl.Published = true })
	writeFile(t, filepath.Join(m.dst, "1.mkv"), []byte("one"))
	old := missing
	defer func() { missing = old }()
	missing = func(path string) (bool, error) {
		if path == lh.ScratchOf(m.src, m.dst) {
			return false, syscall.EIO
		}
		return old(path)
	}
	m.resume(t, true)
	if m.kept(t) != 1 || text(t, filepath.Join(m.src, "1.mkv")) != "one" {
		t.Fatalf("entries = %d, want it kept and nothing moved", m.kept(t))
	}
	missing = old
	m.resume(t, true)
	if m.kept(t) != 0 || text(t, filepath.Join(m.dst, "2.mkv")) != "two" {
		t.Errorf("entries = %d, want the move finished", m.kept(t))
	}
}

// With the source disk away, what is at the destination becomes the download's only
// when this move put it there, by copy or by rename.
func Test_ReconcilePromote_SourceAway(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*promotePayload, string)
		ours   bool
	}{
		"copying":    {func(*promotePayload, string) {}, false},
		"published":  {func(pl *promotePayload, _ string) { pl.Published = true }, true},
		"renamed":    {func(pl *promotePayload, id string) { pl.SourceID = id }, true},
		"old entry":  {func(pl *promotePayload, _ string) { pl.Staged = false }, true},
		"other file": {func(pl *promotePayload, _ string) { pl.SourceID = "1:1" }, false},
	} {
		t.Run(name, func(t *testing.T) {
			m := folderMove(t, func(pl *promotePayload) { pl.Published = false })
			writeFile(t, filepath.Join(m.dst, "x.mkv"), []byte(theirContent))
			dst := m.dst
			info, err := os.Lstat(dst)
			if err != nil {
				t.Fatal(err)
			}
			list, _ := m.pending.List(context.Background())
			pl := decodePromote(list[0])
			c.change(&pl, promoteSourceID(info))
			raw, _ := json.Marshal(pl)
			if err := errors.Join(m.pending.SetPayload(context.Background(), list[0].ID, string(raw)), os.Rename(m.src, m.src+"-away")); err != nil {
				t.Fatal(err)
			}
			m.resume(t, true)
			d, err := m.store.Get(context.Background(), 0, pl.DownloadID)
			if err != nil {
				t.Fatal(err)
			}
			if got := d.FilePath == dst; got != c.ours || c.ours != (m.kept(t) == 0) {
				t.Errorf("download points there: %v, entries: %d, want ours = %v", got, m.kept(t), c.ours)
			}
		})
	}
}

// A file gets its name at the destination as a second one. Cut off before the first
// was taken away, it still is this move's copy; another file there is not.
func Test_ReconcilePromote_FileWithBothNames(t *testing.T) {
	for _, ours := range []bool{true, false} {
		m := newFreshMove(t)
		raw, _ := json.Marshal(promotePayload{DownloadID: 1, Staged: true, Published: true})
		if _, err := m.pending.Add(context.Background(), transfer.Pending{Kind: "promote", Src: m.src, Dst: m.dst, Payload: string(raw)}); err != nil {
			t.Fatal(err)
		}
		scratch := lh.ScratchOf(m.src, m.dst)
		writeFile(t, scratch, []byte(ourContent))
		if ours {
			if err := os.Link(scratch, m.dst); err != nil {
				t.Skip("no links here:", err)
			}
		} else {
			writeFile(t, m.dst, []byte(theirContent))
		}
		m.resume(t, true)
		if !ours {
			m.untouched(t)
			continue
		}
		if text(t, m.src) != "" || text(t, scratch) != "" || text(t, m.dst) != ourContent || m.kept(t) != 0 {
			t.Errorf("source %q, scratch %q, destination %q, entries %d", text(t, m.src), text(t, scratch), text(t, m.dst), m.kept(t))
		}
	}
}

// otherDisk is a folder on another filesystem than near.
func otherDisk(t *testing.T, near string) string {
	t.Helper()
	dev := func(path string) uint64 {
		var st syscall.Stat_t
		if err := syscall.Stat(path, &st); err != nil {
			return 0
		}
		return uint64(st.Dev) // #nosec G115 -- only compared
	}
	for _, root := range []string{"/dev/shm", "/var/tmp"} {
		if d := dev(root); d == 0 || d == dev(near) {
			continue
		}
		if dir, err := os.MkdirTemp(root, "jackui-test-"); err == nil {
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			return dir
		}
	}
	t.Skip("no second filesystem here")
	return ""
}

// The whole way between two disks: the entry says that the folder took its name, so
// the next start finishes what was left at the source.
func Test_Promote_RecordsThatTheFolderTookItsName(t *testing.T) {
	m := folderMove(t, func(pl *promotePayload) { pl.Queued = true })
	moved := filepath.Join(otherDisk(t, filepath.Dir(m.dst)), "show")
	list, _ := m.pending.List(context.Background())
	pt := list[0]
	if err := m.pending.Remove(context.Background(), pt.ID); err != nil {
		t.Fatal(err)
	}
	pt.Dst, m.dst = moved, moved
	if _, err := m.pending.Add(context.Background(), pt); err != nil {
		t.Fatal(err)
	}
	restore := lh.FailRemovalsForTesting(syscall.EBUSY)
	defer restore()
	m.resume(t, true)
	restore()
	if m.kept(t) != 1 || !hasPendingPromoteIntent(m.pending, m.src, m.dst) {
		t.Fatalf("entries = %d, want one that owns the destination", m.kept(t))
	}
	if text(t, filepath.Join(m.src, "1.mkv")) != "one" || text(t, filepath.Join(m.dst, "1.mkv")) != "one" {
		t.Error("the folder is not on both sides")
	}
	m.resume(t, true)
	if _, err := os.Stat(m.src); !os.IsNotExist(err) || m.kept(t) != 0 {
		t.Errorf("source: %v, entries: %d", err, m.kept(t))
	}
}
