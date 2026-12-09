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

func TestResolveFailClosedOnRootMetadata(t *testing.T) {
	ns, root := testNamespace(t)
	marker := filepath.Join(root, atrest.MarkerName)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if _, err := ns.Resolve(""); err == nil {
		t.Fatal("a root without a marker resolved as a valid namespace")
	}
	if err := os.WriteFile(marker, []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ns.Resolve(""); err == nil {
		t.Fatal("a root with a forged marker resolved")
	}
	if _, err := ns.Resolve("a/../b"); err == nil {
		t.Fatal("Resolve accepted a traversal component")
	}
}

func TestResolveRefusesSymlinks(t *testing.T) {
	ns, root := testNamespace(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "x"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "x"), filepath.Join(root, "flink")); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"link", "link/x", "flink"} {
		if _, err := ns.Resolve(rel); err == nil {
			t.Fatalf("Resolve(%q) followed a symlink", rel)
		}
	}
	if _, err := ns.EnsureDir("link"); err == nil {
		t.Fatal("EnsureDir adopted a symlink")
	}
}

func TestEnsureDirOverLegacyFileIsRefused(t *testing.T) {
	ns, root := testNamespace(t)
	if err := os.WriteFile(filepath.Join(root, "Movies"), []byte("f"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ns.EnsureDir("Movies"); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("EnsureDir over a plaintext file = %v, want ErrExist", err)
	}
}

func TestAdoptLegacyDirIsIdempotentAndRefusedWhenReadOnly(t *testing.T) {
	ns, root := testNamespace(t)
	legacy := filepath.Join(root, "Old")
	if err := os.Mkdir(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	first, err := ns.EnsureDir("Old")
	if err != nil || first != legacy {
		t.Fatalf("first adopt = %q, %v", first, err)
	}
	markerBefore, err := os.ReadFile(filepath.Join(legacy, atrest.MarkerName))
	if err != nil {
		t.Fatal(err)
	}
	if again, err := ns.EnsureDir("Old"); err != nil || again != legacy {
		t.Fatalf("second adopt = %q, %v", again, err)
	}
	markerAfter, _ := os.ReadFile(filepath.Join(legacy, atrest.MarkerName))
	if string(markerBefore) != string(markerAfter) {
		t.Fatal("re-adopting rewrote the directory identity")
	}

	ro := filepath.Join(root, "Frozen")
	if err := os.Mkdir(ro, 0o755); err != nil {
		t.Fatal(err)
	}
	readOnlyDir(t, ro)
	if _, err := ns.EnsureDir("Frozen"); err == nil {
		t.Fatal("adopted a directory whose marker cannot be written")
	}
}

func TestCreateProtectedDirReportsMkdirFailure(t *testing.T) {
	ns, root := testNamespace(t)
	readOnlyDir(t, root)
	if _, err := ns.EnsureDir("New"); err == nil {
		t.Fatal("EnsureDir ignored an unwritable parent")
	}
	if _, err := ns.EnsureFile("f.mkv"); err == nil {
		t.Fatal("EnsureFile ignored an unwritable index")
	}
}

func TestListFailClosedAndHidesInternals(t *testing.T) {
	ns, root := testNamespace(t)
	writeFile(t, ns, "a.mkv", []byte("a"))
	for _, junk := range []string{tempPrefix + "123", "x.mkv.migrating-abc"} {
		if err := os.WriteFile(filepath.Join(root, junk), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := ns.List("")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "a.mkv" || !entries[0].Encrypted {
		t.Fatalf("internals leaked into the listing: %+v", entries)
	}
	if _, err := ns.List("missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("List(missing) = %v", err)
	}
	if _, err := ns.List("a.mkv"); err == nil {
		t.Fatal("List of a file succeeded")
	}
}

func TestListRejectsForgedMarkerInSubdirectory(t *testing.T) {
	ns, _ := testNamespace(t)
	dir, err := ns.EnsureDir("Sub")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, atrest.MarkerName), []byte("forged"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ns.List("Sub"); err == nil {
		t.Fatal("List accepted a forged marker")
	}
	if _, err := ns.EnsureFile("Sub/f.mkv"); err == nil {
		t.Fatal("EnsureFile wrote into a directory with a forged marker")
	}
}

func TestReadMetaUnreadableMarker(t *testing.T) {
	ns, root := testNamespace(t)
	marker := filepath.Join(root, atrest.MarkerName)
	if err := os.Chmod(marker, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(marker, 0o644) })
	if f, err := os.Open(marker); err == nil {
		_ = f.Close()
		t.Skip("file permissions are not enforced (running as root?)")
	}
	if _, err := ns.List(""); err == nil {
		t.Fatal("List succeeded with an unreadable marker")
	}
}

func TestEnsureUnderEdgeCases(t *testing.T) {
	root := t.TempDir()
	if _, err := ensureUnder("relative", "/abs/elsewhere"); err == nil {
		t.Fatal("mixed relative/absolute paths were accepted")
	}
	if got, err := ensureUnder(root, root); err != nil || got != root {
		t.Fatalf("root itself = %q, %v", got, err)
	}
	missing := filepath.Join(root, "no", "such")
	if got, err := ensureUnder(root, missing); err != nil || got != missing {
		t.Fatalf("missing tail = %q, %v", got, err)
	}
	file := filepath.Join(root, "f")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureUnder(root, filepath.Join(file, "child")); err == nil {
		t.Fatal("a path beneath a regular file was accepted")
	}
}

func TestWriteAtomicFailures(t *testing.T) {
	dir := t.TempDir()
	if err := writeAtomic(filepath.Join(dir, "missing", "x"), []byte("d")); err == nil {
		t.Fatal("writeAtomic into a missing directory succeeded")
	}
	// Renaming a file over a non-empty directory fails and leaves no temp file.
	target := filepath.Join(dir, "t")
	if err := os.MkdirAll(filepath.Join(target, "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeAtomic(target, []byte("d")); err == nil {
		t.Fatal("writeAtomic replaced a non-empty directory")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), tempPrefix) {
			t.Fatalf("temp file leaked: %s", e.Name())
		}
	}
}

func TestPathHelpers(t *testing.T) {
	if got := splitRel(""); got != nil {
		t.Fatalf("splitRel(\"\") = %v", got)
	}
	if got := splitRel("a/b"); len(got) != 2 || got[1] != "b" {
		t.Fatalf("splitRel = %v", got)
	}
	for _, in := range []string{"", ".", "/", " / "} {
		if got, err := cleanRel(in); err != nil || got != "" {
			t.Fatalf("cleanRel(%q) = %q, %v", in, got, err)
		}
	}
	if got, err := cleanRel(`a\b/`); err != nil || got != "a/b" {
		t.Fatalf("cleanRel backslash = %q, %v", got, err)
	}
	if _, err := cleanRel("a/.."); err == nil {
		t.Fatal("cleanRel accepted ..")
	}
	a, err1 := randomSuffix()
	b, err2 := randomSuffix()
	if err1 != nil || err2 != nil || len(a) != 16 || a == b {
		t.Fatalf("randomSuffix = %q, %q, %v, %v", a, b, err1, err2)
	}
}
