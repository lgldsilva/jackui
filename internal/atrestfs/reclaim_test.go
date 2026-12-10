package atrestfs

import (
	"os"
	"path/filepath"
	"testing"
)

func mustWrite(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustExist(t *testing.T, path string, want bool) {
	t.Helper()
	_, err := os.Lstat(path)
	if got := err == nil; got != want {
		t.Fatalf("%s exists=%v, want %v (%v)", path, got, want, err)
	}
}

// A crash mid-seal leaves a staged container and possibly an index temp file;
// boot reclaims exactly those and nothing that merely looks similar.
func TestReclaimLeftoversRemovesOnlyExactLeftovers(t *testing.T) {
	ns, root := testNamespace(t)
	committed := writeFile(t, ns, "Movies/kept.mkv", []byte("sealed"))
	tmp, _, _, _, err := ns.StageFile("Movies/crashed.mkv")
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, tmp)
	indexTemp := filepath.Join(filepath.Dir(committed), tempPrefix+"123456")
	mustWrite(t, indexTemp)

	// Decoys: user-looking names, a directory, links (never followed/removed).
	userFile := filepath.Join(root, "legacy", "movie.migrating-0123456789abcdef")
	mustWrite(t, userFile)
	almost := filepath.Join(root, "legacy", tempPrefix+"abc")
	mustWrite(t, almost)
	dirLike := filepath.Join(root, "AAAAAAAAAAAAAAAAAAAAAA.migrating-0123456789abcdef")
	if err := os.MkdirAll(dirLike, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	outsideLeftover := filepath.Join(outside, "AAAAAAAAAAAAAAAAAAAAAA.migrating-0123456789abcdef")
	mustWrite(t, outsideLeftover)
	if err := os.Symlink(outside, filepath.Join(root, "link-dir")); err != nil {
		t.Fatal(err)
	}
	linkLeftover := filepath.Join(root, "BBBBBBBBBBBBBBBBBBBBBB.migrating-0123456789abcdef")
	if err := os.Symlink(outsideLeftover, linkLeftover); err != nil {
		t.Fatal(err)
	}

	n, err := ReclaimLeftovers(root)
	if err != nil || n != 2 {
		t.Fatalf("ReclaimLeftovers = %d, %v; want 2, nil", n, err)
	}
	mustExist(t, tmp, false)
	mustExist(t, indexTemp, false)
	for _, keep := range []string{committed, userFile, almost, dirLike, outsideLeftover, linkLeftover} {
		mustExist(t, keep, true)
	}
	if got, err := ns.List("Movies"); err != nil || len(got) != 1 || got[0].Name != "kept.mkv" {
		t.Fatalf("List after reclaim = %+v, %v", got, err)
	}
}

func TestReclaimLeftoversIgnoresNonNamespaces(t *testing.T) {
	plain := t.TempDir()
	leftover := filepath.Join(plain, "AAAAAAAAAAAAAAAAAAAAAA.migrating-0123456789abcdef")
	mustWrite(t, leftover)
	if n, err := ReclaimLeftovers(plain); n != 0 || err != nil {
		t.Fatalf("unmarked root: %d, %v", n, err)
	}
	mustExist(t, leftover, true)
	if n, err := ReclaimLeftovers(filepath.Join(plain, "missing")); n != 0 || err != nil {
		t.Fatalf("missing root: %d, %v", n, err)
	}
}

// The mount root may itself be a link: it is resolved once, then walked.
func TestReclaimLeftoversThroughLinkedRoot(t *testing.T) {
	ns, root := testNamespace(t)
	tmp, _, _, _, err := ns.StageFile("a.bin")
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, tmp)
	link := filepath.Join(t.TempDir(), "mnt")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	if n, err := ReclaimLeftovers(link); n != 1 || err != nil {
		t.Fatalf("linked root: %d, %v", n, err)
	}
	mustExist(t, tmp, false)
}

func TestReclaimLeftoversReportsErrorsAndKeepsGoing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	ns, root := testNamespace(t)
	tmp, _, _, _, err := ns.StageFile("a.bin")
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, tmp)
	locked := filepath.Join(root, "locked")
	mustWrite(t, filepath.Join(locked, tempPrefix+"1"))
	if err := os.Chmod(locked, 0o500); err != nil { // listable, not writable
		t.Fatal(err)
	}
	unreadable := filepath.Join(root, "unreadable")
	if err := os.MkdirAll(unreadable, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755); _ = os.Chmod(unreadable, 0o755) })
	n, err := ReclaimLeftovers(root)
	if n != 1 || err == nil {
		t.Fatalf("ReclaimLeftovers = %d, %v; want 1 and an error", n, err)
	}
	mustExist(t, tmp, false)
	// A marker that cannot even be checked is an error, not "not a mount".
	if err := os.Chmod(root, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o755) })
	if _, err := ReclaimLeftovers(root); err == nil {
		t.Fatal("unreadable root reported no error")
	}
}

// Regression: an adapter bug mapped file paths from the protected directory,
// so the namespace recorded digest→digest and listings showed digests. The next
// ensure of the real name heals the entry.
func TestEnsureHealsADigestRecordedAsItsOwnName(t *testing.T) {
	ns, _ := testNamespace(t)
	dir, err := ns.EnsureDir("alice")
	if err != nil {
		t.Fatal(err)
	}
	digest := filepath.Base(dir)
	if _, err := ns.EnsureDir(digest); err != nil { // the old bug's call
		t.Fatal(err)
	}
	if got, _ := ns.List(""); len(got) != 1 || got[0].Name != digest {
		t.Fatalf("precondition: List = %+v, want the corrupted digest name", got)
	}
	if _, err := ns.EnsureFile("alice/x.bin"); err != nil {
		t.Fatal(err)
	}
	if got, err := ns.List(""); err != nil || len(got) != 1 || got[0].Name != "alice" {
		t.Fatalf("List after heal = %+v, %v; want alice", got, err)
	}
}
