package handlers

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	lh "github.com/lgldsilva/jackui/internal/handlers/local"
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
	for name, published := range map[string]bool{"copying": false, "about to take its name": true} {
		t.Run(name, func(t *testing.T) {
			m := folderMove(t, func(pl *promotePayload) { pl.Published = published })
			writeFile(t, filepath.Join(lh.ScratchOf(m.src, m.dst), "1.mkv"), []byte("one"))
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
	if os.Geteuid() == 0 {
		t.Skip("root deletes anything")
	}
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
	if err := os.Chmod(m.src, 0o500); err != nil { // #nosec G302 -- its files cannot be deleted
		t.Fatal(err)
	}
	m.resume(t, true)
	_ = os.Chmod(m.src, 0o700) // #nosec G302 -- a folder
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
