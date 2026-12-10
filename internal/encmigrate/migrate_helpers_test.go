package encmigrate

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/atrest"
)

func TestIsContainerClassifiesInputs(t *testing.T) {
	dir := t.TempDir()
	key := testKey()
	if _, _, err := isContainer(filepath.Join(dir, "absent")); err == nil {
		t.Fatal("missing file accepted")
	}
	for name, data := range map[string][]byte{"empty": nil, "tiny": []byte("ab"), "text": []byte("just some plaintext")} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		enc, size, err := isContainer(p)
		if err != nil || enc || size != int64(len(data)) {
			t.Fatalf("%s: enc=%v size=%d err=%v", name, enc, size, err)
		}
	}
	good := filepath.Join(dir, "good")
	buildContainer(t, good, []byte("0123456789"), key)
	if enc, size, err := isContainer(good); err != nil || !enc || size != 10 {
		t.Fatalf("container: enc=%v size=%d err=%v", enc, size, err)
	}
	if _, _, err := isContainer(dir); err == nil {
		t.Fatal("a directory was classified")
	}
}

func TestMigrateFileRefusesMismatchedExistingContainer(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	key := testKey()
	ns := mustNS(t, root, key)
	write(t, root, "same.bin", []byte("AAAA"))
	// Same size, different content: the plaintext must NOT be deleted on the
	// strength of a container that does not hold it.
	disk, err := ns.EnsureFile("same.bin")
	if err != nil {
		t.Fatal(err)
	}
	buildContainer(t, disk, []byte("BBBB"), key)
	_, err = migrateFile(context.Background(), root, ns, key, "same.bin", func(Progress) {}, &Progress{})
	// The container is newer than the plaintext, so neither wins: a conflict.
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("migrateFile = %v, want a conflict", err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "same.bin")); string(b) != "AAAA" {
		t.Fatalf("plaintext lost: %q", b)
	}
}

func TestMigrateFileRefusesNonContainerAtDigestPath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	key := testKey()
	ns := mustNS(t, root, key)
	write(t, root, "a.bin", []byte("plain"))
	disk, err := ns.EnsureFile("a.bin")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(disk, []byte("not a container"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := migrateFile(context.Background(), root, ns, key, "a.bin", func(Progress) {}, &Progress{}); err == nil {
		t.Fatal("a non-container at the protected name was accepted")
	}
}

func TestMigrateFileDamagedExistingContainer(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	key := testKey()
	ns := mustNS(t, root, key)
	write(t, root, "a.bin", []byte("plain"))
	disk, err := ns.EnsureFile("a.bin")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(disk, []byte(atrest.Magic), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = migrateFile(context.Background(), root, ns, key, "a.bin", func(Progress) {}, &Progress{})
	if err == nil || !strings.Contains(err.Error(), "damaged container") {
		t.Fatalf("migrateFile = %v", err)
	}
}

func TestRemoveUnchangedBranches(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "gone")
	st, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := removeUnchanged(missing, st); err != nil {
		t.Fatalf("already-removed source = %v", err)
	}
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(file)
	if err := os.WriteFile(file, []byte("v2-longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := removeUnchanged(file, before); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("changed source = %v", err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal("a changed source was removed")
	}
	if err := removeUnchanged(filepath.Join(file, "child"), before); err == nil {
		t.Fatal("stat failure other than not-exist was swallowed")
	}
	now, _ := os.Stat(file)
	if err := removeUnchanged(file, now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("unchanged source was kept")
	}
}

func TestWriteContainerFailures(t *testing.T) {
	dir := t.TempDir()
	key := testKey()
	src := filepath.Join(dir, "src")
	if err := os.WriteFile(src, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := &Progress{}
	noop := func(Progress) {}
	ctx := context.Background()
	if err := writeContainer(ctx, filepath.Join(dir, "absent"), filepath.Join(dir, "d1"), key, 3, noop, st); err == nil {
		t.Fatal("missing source accepted")
	}
	if err := writeContainer(ctx, src, filepath.Join(dir, "no", "such", "d2"), key, 3, noop, st); err == nil {
		t.Fatal("unwritable destination accepted")
	}
	if err := writeContainer(ctx, src, filepath.Join(dir, "d3"), []byte("short"), 3, noop, st); err == nil {
		t.Fatal("bad scope key accepted")
	}
	// A source that errors mid-read (a directory) must fail, not truncate.
	if err := writeContainer(ctx, dir, filepath.Join(dir, "d4"), key, 3, noop, st); err == nil {
		t.Fatal("unreadable source accepted")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := writeContainer(cancelled, src, filepath.Join(dir, "d5"), key, 3, noop, st); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled write = %v", err)
	}
	// Declared size smaller than the source: the writer refuses the overrun.
	if err := writeContainer(ctx, src, filepath.Join(dir, "d6"), key, 1, noop, st); err == nil {
		t.Fatal("source longer than the declared size accepted")
	}
}

func TestVerifyEqualDetectsTamperedCiphertext(t *testing.T) {
	dir := t.TempDir()
	key := testKey()
	data := []byte(strings.Repeat("payload-", 4096))
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, data, 0o644); err != nil {
		t.Fatal(err)
	}
	container := filepath.Join(dir, "c")
	buildContainer(t, container, data, key)
	if err := verifyEqual(context.Background(), plain, container, key); err != nil {
		t.Fatalf("intact container rejected: %v", err)
	}
	raw, err := os.ReadFile(container)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 0xff
	if err := os.WriteFile(container, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyEqual(context.Background(), plain, container, key); err == nil {
		t.Fatal("tampered ciphertext verified")
	}
	if err := verifyEqual(context.Background(), filepath.Join(dir, "absent"), container, key); err == nil {
		t.Fatal("missing plaintext verified")
	}
	if err := verifyEqual(context.Background(), plain, filepath.Join(dir, "absent"), key); err == nil {
		t.Fatal("missing container verified")
	}
	short := filepath.Join(dir, "short")
	if err := os.WriteFile(short, []byte("tiny"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := hashContainer(context.Background(), short, key); err == nil {
		t.Fatal("a file shorter than a header was hashed")
	}
	if _, err := hashContainer(context.Background(), filepath.Join(dir, "absent"), key); err == nil {
		t.Fatal("missing container hashed")
	}
	garbage := filepath.Join(dir, "garbage")
	if err := os.WriteFile(garbage, make([]byte, atrest.HeaderSize), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := hashContainer(context.Background(), garbage, key); err == nil {
		t.Fatal("a zeroed header was parsed")
	}
}

func TestScanAndRemoveStaging(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	write(t, root, "Show/ep1.mkv", []byte("e1"))
	write(t, root, "Show/"+stagingFile, []byte("half"))
	age(t, filepath.Join(root, "Show", stagingFile))
	write(t, root, ".jackui-atrest-tmp", []byte("t"))
	if err := removeStaging(root); err != nil {
		t.Fatal(err)
	}
	if left := stagingLeftovers(t, root); left != 0 {
		t.Fatalf("%d staging files left", left)
	}
	files, dirs, total, err := scan(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0] != filepath.Join("Show", "ep1.mkv") || total != 2 {
		t.Fatalf("scan files=%v total=%d", files, total)
	}
	if len(dirs) != 1 || dirs[0] != "Show" {
		t.Fatalf("scan dirs=%v", dirs)
	}
	absent := filepath.Join(t.TempDir(), "absent")
	if err := removeStaging(absent); err == nil {
		t.Fatal("removeStaging on a missing root succeeded")
	}
	if _, _, _, err := scan(context.Background(), absent); err == nil {
		t.Fatal("scan on a missing root succeeded")
	}
}

func TestWalkersReportUnreadableDirectories(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	write(t, root, "locked/a.bin", []byte("x"))
	denyAccess(t, filepath.Join(root, "locked"))
	if err := removeStaging(root); err == nil {
		t.Fatal("removeStaging ignored an unreadable directory")
	}
	if _, _, _, err := scan(context.Background(), root); err == nil {
		t.Fatal("scan ignored an unreadable directory")
	}
}

func TestRemoveStagingReportsUndeletableLeftover(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	write(t, root, "d/"+stagingFile, []byte("half"))
	age(t, filepath.Join(root, "d", stagingFile))
	dir := filepath.Join(root, "d")
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	probe := filepath.Join(dir, "probe")
	if f, err := os.Create(probe); err == nil {
		_ = f.Close()
		t.Skip("permissions are not enforced (running as root?)")
	}
	if err := removeStaging(root); err == nil {
		t.Fatal("an undeletable leftover was ignored")
	}
}

func TestAdoptEmptyDirsBranches(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	key := testKey()
	ns := mustNS(t, root, key)
	if err := os.MkdirAll(filepath.Join(root, "empty", "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, root, "full/a.bin", []byte("x"))
	if err := os.WriteFile(filepath.Join(root, "notadir"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// A vanished directory is skipped; a non-empty one is left alone.
	dirs := []string{"empty", "empty/inner", "full", "vanished"}
	if err := adoptEmptyDirs(ns, root, dirs); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "empty", "inner", atrest.MarkerName)); err != nil {
		t.Fatalf("empty directory was not adopted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "full", atrest.MarkerName)); err == nil {
		t.Fatal("a non-empty directory was adopted")
	}
	if err := adoptEmptyDirs(ns, root, []string{"notadir"}); err == nil {
		t.Fatal("a ReadDir failure was swallowed")
	}
	// EnsureDir failure (forged root marker) surfaces with the directory name.
	if err := os.Mkdir(filepath.Join(root, "second"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, atrest.MarkerName), []byte("forged"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := adoptEmptyDirs(ns, root, []string{"second"}); err == nil || !strings.Contains(err.Error(), "second") {
		t.Fatalf("adoptEmptyDirs = %v", err)
	}
}

func TestRunReportsAdoptFailure(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	key := testKey()
	ns := mustNS(t, root, key)
	if err := os.Mkdir(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Forge the root marker so EnsureDir cannot authenticate it.
	if err := os.WriteFile(filepath.Join(root, atrest.MarkerName), []byte("forged"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), ns, root, key, nil); err == nil {
		t.Fatal("Run hid a failed directory adoption")
	}
}

// stagingFile has StageFile's exact name shape.
const stagingFile = "AAAAAAAAAAAAAAAAAAAAAA.migrating-0123456789abcdef"

// age backdates path past the staging grace.
func age(t *testing.T, path string) {
	t.Helper()
	old := time.Now().Add(-2 * stagingGrace)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

// noStagingGrace lets a run reclaim staging of any age for this test.
func noStagingGrace(t *testing.T) {
	t.Helper()
	prev := stagingGrace
	stagingGrace = 0
	t.Cleanup(func() { stagingGrace = prev })
}

// A live writer's fresh staging container survives a run; a user file whose
// name merely contains ".migrating-" is data and gets migrated.
func TestRemoveStagingSparesLiveWritesAndUserFiles(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	write(t, root, "up/"+stagingFile, []byte("upload in flight"))
	write(t, root, "notes.migrating-plan.txt", []byte("user data"))
	if err := removeStaging(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "up", stagingFile)); err != nil {
		t.Fatalf("live staging removed: %v", err)
	}
	files, _, _, err := scan(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0] != "notes.migrating-plan.txt" {
		t.Fatalf("scan = %v, want the user file", files)
	}
}
