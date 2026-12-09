package atrestfs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/atrest"
)

func testNamespace(t *testing.T) (*Namespace, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "Media")
	key := make([]byte, atrest.KeySize)
	for i := range key {
		key[i] = byte(i + 1)
	}
	ns, err := Open(root, key)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return ns, root
}

// writeFile maps rel and writes it, the normal create sequence.
func writeFile(t *testing.T, ns *Namespace, rel string, data []byte) string {
	t.Helper()
	disk, err := ns.EnsureFile(rel)
	if err != nil {
		t.Fatalf("EnsureFile(%q): %v", rel, err)
	}
	if err := os.MkdirAll(filepath.Dir(disk), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(disk, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return disk
}

func TestOpenCreatesRootMarker(t *testing.T) {
	ns, root := testNamespace(t)
	if ns.Root() != root {
		t.Fatalf("root = %q, want %q", ns.Root(), root)
	}
	if _, err := os.Stat(filepath.Join(root, atrest.MarkerName)); err != nil {
		t.Fatalf("root marker: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, atrest.IndexName)); err != nil {
		t.Fatalf("root index: %v", err)
	}
	// Re-opening is idempotent: the identity must not change.
	ns2, err := Open(root, append([]byte(nil), ns.scopeKey...))
	if err != nil {
		t.Fatal(err)
	}
	before, err := ns.Resolve("")
	if err != nil {
		t.Fatal(err)
	}
	after, err := ns2.Resolve("")
	if err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Fatal("reopening changed the root")
	}
}

func TestEnsureAndResolve(t *testing.T) {
	ns, _ := testNamespace(t)
	dir, err := ns.EnsureDir("Movies")
	if err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	if len(filepath.Base(dir)) != 22 {
		t.Fatalf("directory digest = %q", filepath.Base(dir))
	}
	file := writeFile(t, ns, "Movies/Heat (1995).mkv", []byte("movie"))
	if len(filepath.Base(file)) != 22 || filepath.Base(file) == "Heat (1995).mkv" {
		t.Fatalf("file digest = %q", filepath.Base(file))
	}
	got, err := ns.Resolve("Movies/Heat (1995).mkv")
	if err != nil || got != file {
		t.Fatalf("Resolve = %q, %v; want %q", got, err, file)
	}
	// Same name under another parent is a different digest.
	other := writeFile(t, ns, "Shows/Heat (1995).mkv", []byte("movie"))
	if filepath.Base(other) == filepath.Base(file) {
		t.Fatal("same name in two parents produced one digest")
	}
	entries, err := ns.List("Movies")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "Heat (1995).mkv" || !entries[0].Encrypted || entries[0].IsDir {
		t.Fatalf("listing = %+v", entries)
	}
	rootEntries, err := ns.List("")
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, e := range rootEntries {
		names[e.Name] = e.IsDir
	}
	if !names["Movies"] || !names["Shows"] {
		t.Fatalf("root listing = %+v", rootEntries)
	}
}

func TestLegacyPlaintextStaysVisible(t *testing.T) {
	ns, root := testNamespace(t)
	if err := os.WriteFile(filepath.Join(root, "legacy.nfo"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ns.Resolve("legacy.nfo")
	if err != nil {
		t.Fatalf("resolve legacy: %v", err)
	}
	if got != filepath.Join(root, "legacy.nfo") {
		t.Fatalf("legacy resolved to %q", got)
	}
	entries, err := ns.List("")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		if e.Name == "legacy.nfo" && !e.Encrypted {
			found = true
		}
	}
	if !found {
		t.Fatalf("legacy entry missing from listing: %+v", entries)
	}
	// A new write with the same plaintext name gets a digest, not the legacy
	// name: new content is always protected.
	disk, err := ns.EnsureFile("legacy.nfo")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(disk) == "legacy.nfo" {
		t.Fatal("new write reused the plaintext name")
	}
}

func TestRenameKeepsDirectoryChildren(t *testing.T) {
	ns, _ := testNamespace(t)
	child := writeFile(t, ns, "Movies/Heat/a.mkv", []byte("a"))
	if err := ns.Rename("Movies/Heat", "Movies/Heat 1995"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	got, err := ns.Resolve("Movies/Heat 1995/a.mkv")
	if err != nil {
		t.Fatalf("resolve after rename: %v", err)
	}
	if filepath.Base(got) != filepath.Base(child) {
		t.Fatalf("child digest changed: %q -> %q", filepath.Base(child), filepath.Base(got))
	}
	entries, err := ns.List("Movies")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "Heat 1995" || !entries[0].IsDir {
		t.Fatalf("parent listing = %+v", entries)
	}
	// The old path is gone.
	if _, err := ns.Resolve("Movies/Heat"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("old path still resolves: %v", err)
	}
}

func TestRenameFileUpdatesListing(t *testing.T) {
	ns, _ := testNamespace(t)
	writeFile(t, ns, "a.mkv", []byte("a"))
	if err := ns.Rename("a.mkv", "b.mkv"); err != nil {
		t.Fatal(err)
	}
	entries, err := ns.List("")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "b.mkv" {
		t.Fatalf("listing = %+v", entries)
	}
	if _, err := ns.Resolve("b.mkv"); err != nil {
		t.Fatal(err)
	}
}

func TestRemoveAndRootGuard(t *testing.T) {
	ns, _ := testNamespace(t)
	writeFile(t, ns, "Movies/a.mkv", []byte("a"))
	if err := ns.Remove("Movies/a.mkv"); err != nil {
		t.Fatalf("Remove file: %v", err)
	}
	if _, err := ns.Resolve("Movies/a.mkv"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("removed file resolves: %v", err)
	}
	if err := ns.Remove(""); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("remove root: %v, want fs.ErrInvalid", err)
	}
	if err := ns.Rename("", "x"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("rename root: %v, want fs.ErrInvalid", err)
	}
}

func TestInvalidAndMissingPaths(t *testing.T) {
	ns, _ := testNamespace(t)
	for _, bad := range []string{"../x", "a/../../b", "a//b", "a/./b"} {
		if _, err := ns.Resolve(bad); err == nil {
			t.Fatalf("Resolve(%q) accepted a traversal", bad)
		}
	}
	if _, err := ns.Resolve("missing/file.mkv"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing path: %v", err)
	}
	if _, err := Open(t.TempDir(), []byte{1}); err == nil {
		t.Fatal("Open accepted a short scope key")
	}
}

func TestLongNamesAndNonASCII(t *testing.T) {
	ns, _ := testNamespace(t)
	long := strings.Repeat("a", 255)
	for _, name := range []string{long, "日本語.mkv", ".hidden"} {
		disk := writeFile(t, ns, name, []byte("x"))
		if len(filepath.Base(disk)) != 22 {
			t.Fatalf("digest for %q = %q", name, filepath.Base(disk))
		}
		if got, err := ns.Resolve(name); err != nil || got != disk {
			t.Fatalf("Resolve(%q) = %q, %v", name, got, err)
		}
	}
}

func TestTamperedMarkerFailsClosed(t *testing.T) {
	ns, root := testNamespace(t)
	path := filepath.Join(root, atrest.MarkerName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 0xff
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ns.Resolve(""); !errors.Is(err, atrest.ErrDamage) {
		t.Fatalf("tampered marker: %v, want ErrDamage", err)
	}
}

func TestRemoveDirectorySubtree(t *testing.T) {
	ns, _ := testNamespace(t)
	writeFile(t, ns, "Movies/a.mkv", []byte("a"))
	writeFile(t, ns, "Movies/b.mkv", []byte("b"))
	if err := ns.Remove("Movies"); err != nil {
		t.Fatalf("Remove dir: %v", err)
	}
	entries, err := ns.List("")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name == "Movies" {
			t.Fatalf("removed directory still listed: %+v", entries)
		}
	}
	if _, err := ns.Resolve("Movies"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("removed directory resolves: %v", err)
	}
	if err := ns.Remove("Movies"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("remove missing: %v, want fs.ErrNotExist", err)
	}
}

func TestRenameErrors(t *testing.T) {
	ns, _ := testNamespace(t)
	writeFile(t, ns, "a.mkv", []byte("a"))
	writeFile(t, ns, "b.mkv", []byte("b"))
	if err := ns.Rename("a.mkv", "b.mkv"); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("rename onto existing: %v, want fs.ErrExist", err)
	}
	if err := ns.Rename("missing.mkv", "x.mkv"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("rename missing: %v, want fs.ErrNotExist", err)
	}
	// Rename across directories updates both indexes.
	writeFile(t, ns, "Movies/c.mkv", []byte("c"))
	if err := ns.Rename("a.mkv", "Movies/a.mkv"); err != nil {
		t.Fatalf("cross-dir rename: %v", err)
	}
	if _, err := ns.Resolve("Movies/a.mkv"); err != nil {
		t.Fatal(err)
	}
	if _, err := ns.Resolve("a.mkv"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("old path still resolves")
	}
}

func TestEnsureDirIdempotent(t *testing.T) {
	ns, _ := testNamespace(t)
	first, err := ns.EnsureDir("Movies")
	if err != nil {
		t.Fatal(err)
	}
	second, err := ns.EnsureDir("Movies")
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("EnsureDir moved the directory: %q -> %q", first, second)
	}
}

func TestListDropsVanishedEntries(t *testing.T) {
	ns, root := testNamespace(t)
	// An index entry whose disk name vanished must not be served.
	disk, err := ns.EnsureFile("ghost.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(disk) != root {
		t.Fatalf("unexpected disk path %q", disk)
	}
	entries, err := ns.List("")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name == "ghost.mkv" {
			t.Fatal("vanished entry listed")
		}
	}
}

func TestMissingIndexAndMarker(t *testing.T) {
	ns, root := testNamespace(t)
	if err := os.Remove(filepath.Join(root, atrest.IndexName)); err != nil {
		t.Fatal(err)
	}
	// A missing index means "no protected entries", not a crash.
	if _, err := ns.List(""); err != nil {
		t.Fatalf("list without index: %v", err)
	}
	if err := os.Remove(filepath.Join(root, atrest.MarkerName)); err != nil {
		t.Fatal(err)
	}
	if _, err := ns.Resolve(""); err == nil {
		t.Fatal("root marker missing but resolution succeeded")
	}
}

func TestTamperedIndexFailsClosed(t *testing.T) {
	ns, root := testNamespace(t)
	path := filepath.Join(root, atrest.IndexName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 0x01
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ns.List(""); !errors.Is(err, atrest.ErrDamage) {
		t.Fatalf("tampered index: %v, want ErrDamage", err)
	}
}

func TestOpenRejectsFileRoot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path, make([]byte, atrest.KeySize)); err == nil {
		t.Fatal("Open accepted a regular file as a mount root")
	}
}

func TestEnsureUnderFileFails(t *testing.T) {
	ns, _ := testNamespace(t)
	writeFile(t, ns, "Movies", []byte("not a dir"))
	if _, err := ns.EnsureFile("Movies/a.mkv"); err == nil {
		t.Fatal("EnsureFile created a directory under a file")
	}
}

// breakIndex replaces a directory's sealed index with a directory, which makes
// every index read/write fail where the real ones assert on data.
func breakIndex(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, atrest.IndexName)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestIndexFailuresAreReported(t *testing.T) {
	ns, root := testNamespace(t)
	writeFile(t, ns, "a.mkv", []byte("a"))
	breakIndex(t, root)
	if _, err := ns.List(""); err == nil {
		t.Fatal("List succeeded with an unreadable index")
	}
	if _, err := ns.EnsureFile("b.mkv"); err == nil {
		t.Fatal("EnsureFile succeeded with an unwritable index")
	}
	if err := ns.Remove("a.mkv"); err == nil {
		t.Fatal("Remove succeeded with an unwritable index")
	}
}

func TestRenameIndexFailureIsReported(t *testing.T) {
	ns, root := testNamespace(t)
	writeFile(t, ns, "a.mkv", []byte("a"))
	breakIndex(t, root)
	if err := ns.Rename("a.mkv", "b.mkv"); err == nil {
		t.Fatal("Rename succeeded with an unwritable index")
	}
}

func TestEnsureChildDirFailurePropagates(t *testing.T) {
	ns, root := testNamespace(t)
	writeFile(t, ns, "Movies", []byte("file"))
	// Resolving into the file-as-directory must fail, not create anything.
	if _, err := ns.EnsureDir("Movies/Sub"); err == nil {
		t.Fatal("EnsureDir under a file succeeded")
	}
	entries, err := ns.List("")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "Movies" {
		t.Fatalf("listing after failed ensure = %+v", entries)
	}
	_ = root
}

func TestOpenFailsWhenIndexCannotBeWritten(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	// A missing marker forces creation, whose index write lands on a directory.
	if err := os.Mkdir(filepath.Join(root, atrest.IndexName), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(root, make([]byte, atrest.KeySize)); err == nil {
		t.Fatal("Open succeeded with an unwritable root index")
	}
}

func TestStageFileDoesNotPublishBeforeCommit(t *testing.T) {
	ns, _ := testNamespace(t)
	tmp, final, commit, _, err := ns.StageFile("a.mkv")
	if err != nil {
		t.Fatalf("StageFile: %v", err)
	}
	if err := os.WriteFile(tmp, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ns.Resolve("a.mkv"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("staged file resolved before commit: %v", err)
	}
	if err := commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if got, err := ns.Resolve("a.mkv"); err != nil || got != final {
		t.Fatalf("resolve after commit = %q, %v; want %q", got, err, final)
	}
	// Aborted staging never becomes resolvable.
	tmp2, _, _, abort2, err := ns.StageFile("b.mkv")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(tmp2, []byte("y"), 0o644)
	abort2()
	if _, err := ns.Resolve("b.mkv"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("aborted staging resolved: %v", err)
	}
}

func TestEnsureAdoptsLegacyDirectoryInPlace(t *testing.T) {
	ns, root := testNamespace(t)
	legacy := filepath.Join(root, "Movies", "old.mkv")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("plain"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Writing into the legacy directory adopts it instead of creating a digest
	// twin that would shadow the name.
	if _, err := ns.EnsureFile("Movies/new.mkv"); err != nil {
		t.Fatalf("EnsureFile: %v", err)
	}
	entries, err := ns.List("")
	if err != nil {
		t.Fatal(err)
	}
	names := 0
	for _, e := range entries {
		if e.Name == "Movies" {
			names++
			if !e.IsDir {
				t.Fatal("Movies not a dir")
			}
		}
	}
	if names != 1 {
		t.Fatalf("Movies appears %d times: %+v", names, entries)
	}
	if _, err := os.Stat(filepath.Join(root, "Movies", atrest.MarkerName)); err != nil {
		t.Fatalf("legacy dir was not adopted: %v", err)
	}
	// The legacy file is still resolvable/readable.
	if got, err := ns.Resolve("Movies/old.mkv"); err != nil || got != legacy {
		t.Fatalf("legacy file = %q, %v", got, err)
	}
}

func TestEnsureRejectsSymlinkComponents(t *testing.T) {
	ns, root := testNamespace(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := ns.EnsureFile("link/x.mkv"); err == nil {
		t.Fatal("EnsureFile followed a symlinked component")
	}
	if _, _, _, _, err := ns.StageFile("link/y.mkv"); err == nil {
		t.Fatal("StageFile followed a symlinked component")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("wrote through symlink: %v", entries[0].Name())
	}
}

func TestOpenExistingDoesNotCreateMetadata(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenExisting(root, make([]byte, atrest.KeySize)); err == nil {
		t.Fatal("OpenExisting accepted an unmarked directory")
	}
	if _, err := os.Stat(filepath.Join(root, atrest.MarkerName)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("OpenExisting wrote a marker")
	}
}
