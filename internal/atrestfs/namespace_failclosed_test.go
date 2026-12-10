package atrestfs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/atrest"
)

// readOnlyDir makes dir unwritable for the test and restores it on cleanup.
// The suite never runs as root in CI; skip when permissions are not enforced.
func readOnlyDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	probe, err := os.CreateTemp(dir, "probe-*")
	if err == nil {
		_ = probe.Close()
		_ = os.Remove(probe.Name())
		t.Skip("directory permissions are not enforced (running as root?)")
	}
}

func TestOpenRejectsBadKeyAndUnusableRoot(t *testing.T) {
	if _, err := Open(t.TempDir(), []byte("short")); !errors.Is(err, atrest.ErrKey) {
		t.Fatalf("Open with a short key = %v, want ErrKey", err)
	}
	if _, err := OpenExisting(t.TempDir(), []byte("short")); !errors.Is(err, atrest.ErrKey) {
		t.Fatalf("OpenExisting with a short key = %v, want ErrKey", err)
	}
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(filepath.Join(file, "sub"), make([]byte, atrest.KeySize)); err == nil {
		t.Fatal("Open created a root under a regular file")
	}
}

func TestOpenExistingAuthenticatesTheRootMarker(t *testing.T) {
	ns, root := testNamespace(t)
	key := append([]byte(nil), ns.scopeKey...)
	got, err := OpenExisting(root, key)
	if err != nil {
		t.Fatalf("OpenExisting on a valid mount: %v", err)
	}
	if got.Root() != root {
		t.Fatalf("root = %q, want %q", got.Root(), root)
	}
	wrong := append([]byte(nil), key...)
	wrong[0] ^= 0xff
	if _, err := OpenExisting(root, wrong); err == nil {
		t.Fatal("OpenExisting accepted a marker sealed under another key")
	}
}

func TestEnsureFileRejectsBadTargets(t *testing.T) {
	ns, _ := testNamespace(t)
	if _, err := ns.EnsureFile(""); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("EnsureFile(root) = %v, want ErrInvalid", err)
	}
	if _, err := ns.EnsureFile("a/../b"); err == nil {
		t.Fatal("EnsureFile accepted a traversal component")
	}
	if _, err := ns.EnsureDir("a/../b"); err == nil {
		t.Fatal("EnsureDir accepted a traversal component")
	}
	if got, err := ns.EnsureDir(""); err != nil || got != ns.Root() {
		t.Fatalf("EnsureDir(root) = %q, %v", got, err)
	}
}

func TestStageFileRefusals(t *testing.T) {
	ns, _ := testNamespace(t)
	if _, _, _, _, err := ns.StageFile("a/../b"); err == nil {
		t.Fatal("StageFile accepted a traversal component")
	}
	if _, _, _, _, err := ns.StageFile("/"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("StageFile(root) = %v, want ErrInvalid", err)
	}
	writeFile(t, ns, "Movies", []byte("a file, not a directory"))
	if _, _, _, _, err := ns.StageFile("Movies/x.mkv"); err == nil {
		t.Fatal("StageFile staged beneath a regular file")
	}
}

func TestStageCommitFailsWhenTheStagedFileIsGone(t *testing.T) {
	ns, _ := testNamespace(t)
	_, _, commit, abort, err := ns.StageFile("a.mkv")
	if err != nil {
		t.Fatal(err)
	}
	// Nothing was written to tmp: the rename fails and nothing is published.
	if err := commit(); err == nil {
		t.Fatal("commit succeeded without a staged file")
	}
	abort() // aborting a never-written stage is harmless
	if _, err := ns.Resolve("a.mkv"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("failed commit published the name: %v", err)
	}
}

func TestStageCommitReplacesLegacyPlaintextTwin(t *testing.T) {
	ns, root := testNamespace(t)
	legacy := filepath.Join(root, "a.mkv")
	if err := os.WriteFile(legacy, []byte("plain"), 0o644); err != nil {
		t.Fatal(err)
	}
	tmp, final, commit, _, err := ns.StageFile("a.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmp, []byte("cipher"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(legacy); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("legacy plaintext twin survived the commit: %v", err)
	}
	if got, err := ns.Resolve("a.mkv"); err != nil || got != final {
		t.Fatalf("Resolve = %q, %v; want %q", got, err, final)
	}
}

func TestStageCommitReportsIndexFailure(t *testing.T) {
	ns, root := testNamespace(t)
	tmp, _, commit, _, err := ns.StageFile("a.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmp, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	breakIndex(t, root)
	if err := commit(); err == nil {
		t.Fatal("commit ignored an unreadable index")
	}
}

func TestRemoveRefusals(t *testing.T) {
	ns, _ := testNamespace(t)
	if err := ns.Remove("a/../b"); err == nil {
		t.Fatal("Remove accepted a traversal component")
	}
	if err := ns.Remove("missing.mkv"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Remove(missing) = %v, want ErrNotExist", err)
	}
}

func TestRemoveLegacyPlaintextLeavesIndexUntouched(t *testing.T) {
	ns, root := testNamespace(t)
	writeFile(t, ns, "keep.mkv", []byte("k"))
	legacy := filepath.Join(root, "old.mkv")
	if err := os.WriteFile(legacy, []byte("p"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ns.Remove("old.mkv"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(legacy); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("legacy file not removed: %v", err)
	}
	entries, err := ns.List("")
	if err != nil || len(entries) != 1 || entries[0].Name != "keep.mkv" {
		t.Fatalf("entries after removing a legacy name = %+v, %v", entries, err)
	}
}

func TestRemoveReportsFilesystemFailure(t *testing.T) {
	ns, root := testNamespace(t)
	disk := writeFile(t, ns, "a.mkv", []byte("a"))
	readOnlyDir(t, root)
	if err := ns.Remove("a.mkv"); err == nil {
		t.Fatal("Remove ignored a failing unlink")
	}
	if _, err := os.Lstat(disk); err != nil {
		t.Fatalf("file vanished despite the failure: %v", err)
	}
}

func TestRenameRefusals(t *testing.T) {
	ns, _ := testNamespace(t)
	writeFile(t, ns, "a.mkv", []byte("a"))
	writeFile(t, ns, "b.mkv", []byte("b"))
	if err := ns.Rename("a/../x", "c.mkv"); err == nil {
		t.Fatal("Rename accepted a traversal source")
	}
	if err := ns.Rename("a.mkv", "a/../c"); err == nil {
		t.Fatal("Rename accepted a traversal destination")
	}
	if err := ns.Rename("a.mkv", ""); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("Rename onto the root = %v, want ErrInvalid", err)
	}
	if err := ns.Rename("a.mkv", "b.mkv"); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("Rename over an existing name = %v, want ErrExist", err)
	}
	// Neither side was disturbed by the refusals.
	for _, name := range []string{"a.mkv", "b.mkv"} {
		if _, err := ns.Resolve(name); err != nil {
			t.Fatalf("%s lost after refused renames: %v", name, err)
		}
	}
}

func TestRenameLegacyPlaintextSource(t *testing.T) {
	ns, root := testNamespace(t)
	if err := os.WriteFile(filepath.Join(root, "old.mkv"), []byte("p"), 0o644); err != nil {
		t.Fatal(err)
	}
	// In place it would get a digest name the migration (a disk walk) then
	// treats as the plaintext name: refused, the caller seal-copies instead.
	if err := ns.Rename("old.mkv", "new.mkv"); !errors.Is(err, ErrLegacyEntry) {
		t.Fatalf("legacy rename = %v, want ErrLegacyEntry", err)
	}
	disk, err := ns.Resolve("old.mkv")
	if err != nil {
		t.Fatalf("legacy source lost: %v", err)
	}
	if b, _ := os.ReadFile(disk); string(b) != "p" {
		t.Fatalf("content = %q", b)
	}
	// An adopted legacy directory (plaintext name, indexed as itself) too.
	if _, err := ns.EnsureDir("Legacy"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "Old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ns.EnsureDir("Old"); err != nil {
		t.Fatal(err)
	}
	if err := ns.Rename("Old", "New"); !errors.Is(err, ErrLegacyEntry) {
		t.Fatalf("adopted legacy dir rename = %v", err)
	}
}

func TestRenameRefusesLegacyDestination(t *testing.T) {
	ns, root := testNamespace(t)
	writeFile(t, ns, "a.mkv", []byte("a"))
	if err := os.WriteFile(filepath.Join(root, "dst.mkv"), []byte("legacy"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ns.Rename("a.mkv", "dst.mkv"); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("rename onto a legacy name = %v, want fs.ErrExist", err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "dst.mkv")); string(b) != "legacy" {
		t.Fatal("legacy destination touched")
	}
}

func TestRenameReportsFilesystemFailure(t *testing.T) {
	ns, root := testNamespace(t)
	writeFile(t, ns, "a.mkv", []byte("a"))
	readOnlyDir(t, root)
	if err := ns.Rename("a.mkv", "b.mkv"); err == nil {
		t.Fatal("Rename ignored a failing rename")
	}
	if _, err := ns.Resolve("a.mkv"); err != nil {
		t.Fatalf("source lost after failed rename: %v", err)
	}
}
