package local

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
)

// symlinkOutside creates mount/<name> -> a fresh directory outside the mount.
func symlinkOutside(t *testing.T, root, name string) {
	t.Helper()
	if err := os.Symlink(t.TempDir(), filepath.Join(root, name)); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
}

// SEC-3: a not-yet-existing target (mkdir/upload/promote destination) under a
// directory symlink that points outside must not escape the mount.
func TestResolvePath_NonexistentUnderEscapingSymlinkRejected(t *testing.T) {
	root, b := setupTestMount(t)
	symlinkOutside(t, root, "escape")

	for _, rel := range []string{"escape/newdir", "escape/a/b/c.mkv"} {
		if _, err := b.ResolvePath("test", rel); err == nil {
			t.Errorf("ResolvePath(%q): expected symlink escape to be rejected", rel)
		}
	}
}

func TestResolvePath_DanglingSymlinkTargetRejected(t *testing.T) {
	root, b := setupTestMount(t)
	outside := filepath.Join(t.TempDir(), "not-yet")
	if err := os.Symlink(outside, filepath.Join(root, "dangling")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	if _, err := b.ResolvePath("test", "dangling"); err == nil {
		t.Error("expected dangling symlink pointing outside to be rejected")
	}
}

func TestResolvePath_NonexistentInsideMountAllowed(t *testing.T) {
	root, b := setupTestMount(t)
	insideLink := filepath.Join(root, "alias")
	if err := os.Symlink(filepath.Join(root, "movies"), insideLink); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	cases := map[string]string{
		"movies/new/deep/file.mkv": filepath.Join(root, "movies", "new", "deep", "file.mkv"),
		"brand-new":                filepath.Join(root, "brand-new"),
		"alias/newdir":             filepath.Join(insideLink, "newdir"),
	}
	for rel, want := range cases {
		got, err := b.ResolvePath("test", rel)
		if err != nil {
			t.Errorf("ResolvePath(%q): unexpected error %v", rel, err)
			continue
		}
		if got != want {
			t.Errorf("ResolvePath(%q) = %q, want %q", rel, got, want)
		}
	}
}

func TestResolvePath_NonexistentUserSubpathRootAllowed(t *testing.T) {
	root := t.TempDir()
	b := NewBrowser([]config.ExternalMount{{Name: "u", Path: root, UserSubpath: true}})

	got, err := b.ResolvePathFor("u", "new/file.mkv", "alice")
	if err != nil {
		t.Fatalf("unexpected error before the user dir exists: %v", err)
	}
	if want := filepath.Join(root, "alice", "new", "file.mkv"); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Errors other than "does not exist" (here ENOTDIR: a file used as a dir) reject.
func TestResolvePath_OtherResolveErrorsRejected(t *testing.T) {
	_, b := setupTestMount(t)

	if _, err := b.ResolvePath("test", "readme.md/child"); err == nil {
		t.Error("expected a path through a regular file to be rejected")
	}
}

func TestResolvePath_RejectErrorHidesHostPath(t *testing.T) {
	root, b := setupTestMount(t)

	_, err := b.ResolvePath("test", "readme.md/child")
	if err == nil {
		t.Fatal("expected rejection")
	}
	if strings.Contains(err.Error(), root) || strings.Contains(err.Error(), "/") {
		t.Errorf("error leaks a host path: %q", err)
	}
}

// JoinPathFor is lexical only: it keeps paths ResolvePathFor rejects on disk
// grounds, but still refuses traversal.
func TestJoinPathFor_LexicalOnly(t *testing.T) {
	root, b := setupTestMount(t)
	symlinkOutside(t, root, "escape")

	for rel, want := range map[string]string{
		"readme.md/child": filepath.Join(root, "readme.md", "child"),
		"escape/new":      filepath.Join(root, "escape", "new"),
	} {
		got, err := b.JoinPathFor("test", rel, "")
		if err != nil || got != want {
			t.Errorf("JoinPathFor(%q) = %q, %v; want %q", rel, got, err, want)
		}
	}
	for _, rel := range []string{"../x", "/etc", "a/../../x"} {
		if _, err := b.JoinPathFor("test", rel, ""); err == nil {
			t.Errorf("JoinPathFor(%q): expected traversal rejection", rel)
		}
	}
	if _, err := b.JoinPathFor("nope", "x", ""); err == nil {
		t.Error("expected unknown mount error")
	}
}
