package atrestfs

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/atrest"
)

// container writes a container of size bytes at rel under ns's scope; sealed
// seals every unit (a finished file), otherwise only the header exists.
func container(t *testing.T, ns *Namespace, rel string, size int64, sealed bool) string {
	t.Helper()
	disk, err := ns.EnsureFile(rel)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(disk)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w, err := atrest.Create(f, size, ns.scopeKey, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sealed {
		if _, err := w.WriteAt(bytes.Repeat([]byte{1}, int(size)), 0); err != nil {
			t.Fatal(err)
		}
		if err := w.SealRange(0, size); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return disk
}

func TestRemovePartialRemovesOnlyUnfinishedContainers(t *testing.T) {
	ns, root := testNamespace(t)
	partial := container(t, ns, "T/a.bin", 40<<10, false)
	finished := container(t, ns, "T/done.bin", 100, true)
	legacy := filepath.Join(root, "legacy.bin")
	if err := os.WriteFile(legacy, []byte("plaintext library file"), 0o644); err != nil {
		t.Fatal(err)
	}
	foreign := writeFile(t, ns, "T/foreign.bin", bytes.Repeat([]byte{0xEE}, atrest.HeaderSize+10))

	if gone, err := ns.RemovePartial("T/a.bin"); !gone || err != nil {
		t.Fatalf("partial: %v %v", gone, err)
	}
	if _, err := os.Lstat(partial); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("partial container survived")
	}
	if _, err := ns.Resolve("T/a.bin"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("index still resolves the purged name: %v", err)
	}
	for rel, disk := range map[string]string{"T/done.bin": finished, "legacy.bin": legacy, "T/foreign.bin": foreign} {
		if gone, err := ns.RemovePartial(rel); gone || err != nil {
			t.Fatalf("%s: removed=%v err=%v; want kept", rel, gone, err)
		}
		if _, err := os.Lstat(disk); err != nil {
			t.Fatalf("%s was touched: %v", rel, err)
		}
	}
	if gone, err := ns.RemovePartial("T"); gone || err != nil {
		t.Fatalf("a directory must never be purged: %v %v", gone, err)
	}
	if _, err := ns.RemovePartial("T/missing.bin"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
	if _, err := ns.RemovePartial(""); err == nil {
		t.Fatal("the mount root accepted")
	}
}

func TestRemoveEmptyDirKeepsAnythingWithContent(t *testing.T) {
	ns, _ := testNamespace(t)
	container(t, ns, "Show/S1/e1.bin", 10, false)
	if _, err := ns.EnsureDir("Show/Empty"); err != nil {
		t.Fatal(err)
	}
	if gone, err := ns.RemoveEmptyDir("Show"); gone || err != nil {
		t.Fatalf("non-empty dir: %v %v", gone, err)
	}
	if gone, err := ns.RemoveEmptyDir("Show/Empty"); !gone || err != nil {
		t.Fatalf("empty dir: %v %v", gone, err)
	}
	if entries, _ := ns.List("Show"); len(entries) != 1 || entries[0].Name != "S1" {
		t.Fatalf("Show lists %+v, want only S1", entries)
	}
	if gone, err := ns.RemoveEmptyDir("Show/S1/e1.bin"); gone || err == nil {
		t.Fatalf("a file accepted as a directory: %v %v", gone, err)
	}
	if _, err := ns.RemoveEmptyDir(""); err == nil {
		t.Fatal("the mount root accepted")
	}
	if _, err := ns.RemoveEmptyDir("nope"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
}

func TestRemovePartialRefusesBadNamesAndShortFiles(t *testing.T) {
	ns, _ := testNamespace(t)
	if _, err := ns.RemovePartial("a/../b"); err == nil {
		t.Fatal("a traversal name accepted")
	}
	short := writeFile(t, ns, "short.bin", []byte("JENC"))
	if gone, err := ns.RemovePartial("short.bin"); gone || err != nil {
		t.Fatalf("short file: %v %v", gone, err)
	}
	if _, err := os.Lstat(short); err != nil {
		t.Fatal("a short file was removed")
	}
}
