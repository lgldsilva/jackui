package watchfolder

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestClaimMirrorsTheRoute(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "homelab/Movies/a.torrent"), []byte("x"))
	root := openRoot(t, dir)
	r, _ := parseRoute("homelab/Movies/a.torrent")
	got, err := claim(root, r, "00112233aabbccdd")
	if err != nil || got != "_processing/homelab/Movies/00112233aabbccdd__a.torrent" {
		t.Fatalf("claim %q %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, got)); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "_processing")); fi.Mode().Perm() != 0o700 {
		t.Fatalf("_processing mode %v", fi.Mode())
	}
	if _, err := claim(root, r, "00112233aabbccdd"); err == nil {
		t.Fatal("a vanished source must fail the claim")
	}
	if m := tokenName.FindStringSubmatch(path_base(got)); m == nil || m[2] != "a.torrent" {
		t.Fatalf("token name %v", m)
	}
}

func path_base(p string) string { return filepath.Base(p) }

func TestMoveNoReplaceKeepsBothFiles(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "_failed/a.torrent"), []byte("old"))
	writeFile(t, filepath.Join(dir, "p/a.torrent"), []byte("new"))
	writeFile(t, filepath.Join(dir, "p/b.torrent"), []byte("newer"))
	root := openRoot(t, dir)
	got, err := moveNoReplace(root, "p/a.torrent", "_failed", "a.torrent", "abc123")
	if err != nil || got != "_failed/a.abc123.torrent" {
		t.Fatalf("move %q %v", got, err)
	}
	writeFile(t, filepath.Join(dir, "p/a.torrent"), []byte("third"))
	got2, err := moveNoReplace(root, "p/a.torrent", "_failed", "a.torrent", "abc123")
	if err != nil || !strings.HasPrefix(got2, "_failed/a.abc123-") {
		t.Fatalf("second collision %q %v", got2, err)
	}
	for f, want := range map[string]string{"_failed/a.torrent": "old", got: "new", got2: "third"} {
		if b, _ := os.ReadFile(filepath.Join(dir, f)); string(b) != want {
			t.Fatalf("%s = %q, want %q", f, b, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "p/a.torrent")); !os.IsNotExist(err) {
		t.Fatal("source must be gone")
	}
	// A crash between link and unlink: the target is the same file.
	if err := os.Link(filepath.Join(dir, "p/b.torrent"), filepath.Join(dir, "_failed/b.torrent")); err != nil {
		t.Fatal(err)
	}
	if got, err := moveNoReplace(root, "p/b.torrent", "_failed", "b.torrent", "x"); err != nil || got != "_failed/b.torrent" {
		t.Fatalf("resume %q %v", got, err)
	}
	if _, err := moveNoReplace(root, "p/missing", "_failed", "m.torrent", "x"); err == nil {
		t.Fatal("missing source must fail")
	}
}

func TestTryMoveFallsBackWithoutLinks(t *testing.T) {
	if !linkUnsupported(syscall.EPERM) || linkUnsupported(syscall.ENOENT) {
		t.Fatal("link support classification")
	}
	if tagged("a.b.torrent", "t") != "a.b.t.torrent" || tagged("noext", "t") != "noext.t" {
		t.Fatal("tagged")
	}
}

func TestWriteSidecarNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "_failed/a.torrent.error.txt"), []byte("keep"))
	root := openRoot(t, dir)
	if err := writeSidecar(root, "_failed/a.torrent", ReasonInvalidTorrent, "tag"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "_failed/a.torrent.error.txt")); string(b) != "keep" {
		t.Fatal("existing sidecar overwritten")
	}
	b, err := os.ReadFile(filepath.Join(dir, "_failed/a.tag.torrent.error.txt"))
	if err != nil || !strings.Contains(string(b), "invalid_torrent") {
		t.Fatalf("sidecar %q %v", b, err)
	}
	if err := writeSidecar(root, "_failed/a.torrent", ReasonInvalidTorrent, "tag"); err == nil {
		t.Fatal("no free name must error")
	}
	if err := writeSidecar(root, "nodir/a.torrent", ReasonInvalidTorrent, "tag"); err == nil {
		t.Fatal("missing dir must error")
	}
}

func TestPruneEmptyStopsAtProcessing(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"_processing/homelab/A/B", "_processing/homelab/C"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	root := openRoot(t, dir)
	pruneEmpty(root, "_processing/homelab/A/B")
	if _, err := os.Stat(filepath.Join(dir, "_processing/homelab/A")); !os.IsNotExist(err) {
		t.Fatal("empty mirror dirs must go")
	}
	if _, err := os.Stat(filepath.Join(dir, "_processing/homelab/C")); err != nil {
		t.Fatal("a non-empty parent must stay")
	}
	pruneEmpty(root, "elsewhere/x")
}

func TestPurgeDone(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.Local)
	for _, d := range []string{"2026-11-10", "2026-11-11", "2026-12-01", "notes"} {
		writeFile(t, filepath.Join(dir, "_done", d, "x.torrent"), []byte("x"))
	}
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "keep.torrent"), []byte("x"))
	if err := os.Symlink(outside, filepath.Join(dir, "_done", "2020-01-01")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "_done", "2019-01-01"), []byte("a file, not a folder"))
	root := openRoot(t, dir)
	if n := purgeDone(root, now); n != 1 {
		t.Fatalf("purged %d, want only 2026-11-10", n)
	}
	for _, keep := range []string{"_done/2026-11-11", "_done/2026-12-01", "_done/notes", "_done/2019-01-01"} {
		if _, err := os.Lstat(filepath.Join(dir, keep)); err != nil {
			t.Errorf("%s must stay: %v", keep, err)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "keep.torrent")); err != nil {
		t.Fatal("a symlinked folder's target must never be purged")
	}
	if purgeDone(openRoot(t, t.TempDir()), now) != 0 {
		t.Fatal("no _done → nothing")
	}
}

func TestEnsureDirRefusesAFile(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "_done"), []byte("x"))
	if err := ensureDir(openRoot(t, dir), "_done", 0o700); err == nil {
		t.Fatal("a file where a folder should be must fail")
	}
}
