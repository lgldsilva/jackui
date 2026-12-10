package encmigrate

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/atrest"
	"github.com/lgldsilva/jackui/internal/atrestfs"
)

// mustNS opens the mount namespace for the tests.
func mustNS(t *testing.T, root string, key []byte) *atrestfs.Namespace {
	t.Helper()
	ns, err := atrestfs.Open(root, key)
	if err != nil {
		t.Fatalf("open namespace: %v", err)
	}
	return ns
}

func testKey() []byte {
	key := make([]byte, atrest.KeySize)
	for i := range key {
		key[i] = byte(i + 3)
	}
	return key
}

// write writes a plaintext file under root, creating parents.
func write(t *testing.T, root, rel string, data []byte) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// readDecrypted resolves rel through the namespace and returns its plaintext.
func readDecrypted(t *testing.T, ns *atrestfs.Namespace, key []byte, rel string) []byte {
	t.Helper()
	path, err := ns.Resolve(rel)
	if err != nil {
		t.Fatalf("resolve %q: %v", rel, err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	raw := make([]byte, atrest.HeaderSize)
	if _, err := f.ReadAt(raw, 0); err != nil {
		t.Fatal(err)
	}
	h, err := atrest.ParseHeader(raw)
	if err != nil {
		t.Fatal(err)
	}
	fileKey, err := atrest.UnwrapFileKey(raw, key)
	if err != nil {
		t.Fatal(err)
	}
	rs := atrest.NewReadSeeker(f, h, fileKey, nil)
	defer rs.Close()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(rs); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestRunMigratesTree(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	key := testKey()
	big := make([]byte, 40<<10)
	for i := range big {
		big[i] = byte(i * 7)
	}
	write(t, root, "a.txt", []byte("hello root"))
	write(t, root, "Movies/b.mkv", big)
	write(t, root, "Movies/日本語.nfo", []byte("nfo"))
	write(t, root, "Movies/empty.txt", nil)

	var last Progress
	if err := Run(context.Background(), mustNS(t, root, key), root, key, func(p Progress) { last = p }); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if last.FilesTotal != 4 || last.FilesDone != 4 {
		t.Fatalf("progress = %+v", last)
	}
	ns, err := atrestfs.Open(root, key)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string][]byte{
		"a.txt":            []byte("hello root"),
		"Movies/b.mkv":     big,
		"Movies/日本語.nfo":   []byte("nfo"),
		"Movies/empty.txt": {},
	}
	for rel, want := range cases {
		if got := readDecrypted(t, ns, key, rel); !bytes.Equal(got, want) {
			t.Fatalf("%s: decrypted content differs (%d bytes)", rel, len(got))
		}
	}
	// Legacy plaintext NAMES are gone. Directories are adopted in place (marker
	// inside), so "Movies" itself stays as the protected directory.
	if _, err := os.Stat(filepath.Join(root, "a.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("legacy file a.txt still on disk")
	}
	inner, err := os.ReadDir(filepath.Join(root, "Movies"))
	if err != nil {
		t.Fatalf("adopted dir: %v", err)
	}
	for _, e := range inner {
		if e.Name() == "b.mkv" || e.Name() == "日本語.nfo" || e.Name() == "empty.txt" {
			t.Fatalf("legacy name inside Movies: %s", e.Name())
		}
	}
	if _, err := os.Stat(filepath.Join(root, "Movies", atrest.MarkerName)); err != nil {
		t.Fatal("adopted directory has no marker")
	}
	// A second run finds nothing to do (idempotent).
	var again Progress
	if err := Run(context.Background(), mustNS(t, root, key), root, key, func(p Progress) { again = p }); err != nil {
		t.Fatal(err)
	}
	if again.FilesTotal != 0 || again.FilesDone != 0 {
		t.Fatalf("second run = %+v", again)
	}
}

func TestRunResumesAfterCancel(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	key := testKey()
	write(t, root, "a.txt", []byte("first"))
	write(t, root, "b.txt", []byte("second"))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := Run(ctx, mustNS(t, root, key), root, key, func(p Progress) {
		if p.FilesDone >= 1 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted run = %v, want context.Canceled", err)
	}
	// The first file is migrated; the second is still plaintext and intact.
	ns, err := atrestfs.Open(root, key)
	if err != nil {
		t.Fatal(err)
	}
	if got := readDecrypted(t, ns, key, "a.txt"); string(got) != "first" {
		t.Fatalf("a.txt = %q", got)
	}
	if b, err := os.ReadFile(filepath.Join(root, "b.txt")); err != nil || string(b) != "second" {
		t.Fatalf("b.txt after cancel = %q, %v", b, err)
	}
	// Resuming completes both and removes every staging leftover.
	if err := Run(context.Background(), mustNS(t, root, key), root, key, nil); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got := readDecrypted(t, ns, key, "b.txt"); string(got) != "second" {
		t.Fatalf("b.txt = %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "b.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("plaintext b.txt survived resume")
	}
	leftovers := 0
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && strings.Contains(d.Name(), ".migrating-") {
			leftovers++
		}
		return nil
	})
	if leftovers != 0 {
		t.Fatalf("%d staging files left behind", leftovers)
	}
}

func TestRunRefusesDamagedContainer(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	key := testKey()
	write(t, root, "bad.bin", append([]byte(atrest.Magic), []byte("not-a-header")...))
	err := Run(context.Background(), mustNS(t, root, key), root, key, nil)
	if err == nil || !strings.Contains(err.Error(), "damaged container") {
		t.Fatalf("damaged container: %v", err)
	}
	// The source is untouched: migration never destroys evidence.
	if _, statErr := os.Stat(filepath.Join(root, "bad.bin")); statErr != nil {
		t.Fatalf("source removed: %v", statErr)
	}
}

func TestRunFinishesCrashAfterCommit(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	key := testKey()
	write(t, root, "a.txt", []byte("committed before crash"))
	if err := Run(context.Background(), mustNS(t, root, key), root, key, nil); err != nil {
		t.Fatal(err)
	}
	// Simulate the crash window: the container is committed but the plaintext
	// source was never removed.
	write(t, root, "a.txt", []byte("committed before crash"))
	if err := Run(context.Background(), mustNS(t, root, key), root, key, nil); err != nil {
		t.Fatalf("finish: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "a.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("plaintext twin survived the finishing run")
	}
	ns, err := atrestfs.Open(root, key)
	if err != nil {
		t.Fatal(err)
	}
	if got := readDecrypted(t, ns, key, "a.txt"); string(got) != "committed before crash" {
		t.Fatalf("content = %q", got)
	}
}

func TestRunSkipsStagingAndKeepsProtectedDirs(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	key := testKey()
	write(t, root, "a.txt", []byte("a"))
	// Staging leftovers and namespace temp files are ignored.
	write(t, root, "note.txt.migrating-deadbeef", []byte("partial"))
	write(t, root, ".jackui-atrest-tmp", []byte("tmp"))
	ns, err := atrestfs.Open(root, key)
	if err != nil {
		t.Fatal(err)
	}
	protected, err := ns.EnsureDir("Shows")
	if err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), mustNS(t, root, key), root, key, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	// The protected directory keeps its marker even while empty.
	if _, err := os.Stat(filepath.Join(protected, atrest.MarkerName)); err != nil {
		t.Fatalf("protected dir lost its marker: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "note.txt.migrating-deadbeef")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("staging leftover was not reclaimed")
	}
}

func TestRunProgressCountsBytes(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	key := testKey()
	write(t, root, "a", bytes.Repeat([]byte("x"), 100))
	write(t, root, "b", bytes.Repeat([]byte("y"), 250))
	var last Progress
	if err := Run(context.Background(), mustNS(t, root, key), root, key, func(p Progress) { last = p }); err != nil {
		t.Fatal(err)
	}
	if last.BytesTotal != 350 || last.BytesDone != 350 {
		t.Fatalf("bytes progress = %+v", last)
	}
}

func TestCancelMidFileLeavesSourceIntact(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	key := testKey()
	data := bytes.Repeat([]byte("z"), 3<<20)
	write(t, root, "big.bin", data)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := Run(ctx, mustNS(t, root, key), root, key, func(p Progress) {
		if p.BytesDone > 0 { // inside writeContainer's chunk loop
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("mid-file cancel = %v, want context.Canceled", err)
	}
	got, rerr := os.ReadFile(filepath.Join(root, "big.bin"))
	if rerr != nil || !bytes.Equal(got, data) {
		t.Fatalf("source after cancel: %d bytes, err %v", len(got), rerr)
	}
	leftovers := 0
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && strings.Contains(d.Name(), ".migrating-") {
			leftovers++
		}
		return nil
	})
	if leftovers != 0 {
		t.Fatalf("%d staging files left after cancel", leftovers)
	}
}

func TestHelpersFailClosed(t *testing.T) {
	dir := t.TempDir()
	key := testKey()
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A container built from different plaintext must fail verification.
	container := filepath.Join(dir, "container")
	out, err := os.Create(container)
	if err != nil {
		t.Fatal(err)
	}
	w, err := atrest.Create(out, 4, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteAt([]byte("DIFF"), 0); err != nil {
		t.Fatal(err)
	}
	if err := w.SealRange(0, 4); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	_ = out.Close()
	if err := verifyEqual(context.Background(), plain, container, key); err == nil {
		t.Fatal("verifyEqual accepted different content")
	}
	if _, err := hashPlain(context.Background(), filepath.Join(dir, "missing")); err == nil {
		t.Fatal("hashPlain accepted a missing file")
	}
	if _, err := hashContainer(context.Background(), plain, key); err == nil {
		t.Fatal("hashContainer accepted a plaintext file")
	}
	if _, err := hashContainer(context.Background(), container, testKeyWrong()); err == nil {
		t.Fatal("hashContainer accepted the wrong key")
	}
	// isContainer on a plaintext file and on a damaged header.
	if enc, size, err := isContainer(plain); err != nil || enc || size != 4 {
		t.Fatalf("isContainer(plain) = %v,%d,%v", enc, size, err)
	}
	damaged := filepath.Join(dir, "damaged")
	if err := os.WriteFile(damaged, []byte(atrest.Magic), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := isContainer(damaged); err == nil {
		t.Fatal("isContainer accepted a truncated header")
	}
}

func testKeyWrong() []byte {
	key := make([]byte, atrest.KeySize)
	for i := range key {
		key[i] = byte(i + 99)
	}
	return key
}

func TestMigrateFileErrors(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	key := testKey()
	ns, err := atrestfs.Open(root, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrateFile(context.Background(), root, ns, key, "missing.bin", func(Progress) {}, &Progress{}); err == nil {
		t.Fatal("missing source accepted")
	}
	// A committed container of the wrong size must block, not overwrite.
	write(t, root, "a.bin", []byte("plaintext"))
	container, err := ns.EnsureFile("a.bin")
	if err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(container)
	if err != nil {
		t.Fatal(err)
	}
	w, err := atrest.Create(out, 1, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	_ = out.Close()
	if _, err := migrateFile(context.Background(), root, ns, key, "a.bin", func(Progress) {}, &Progress{}); err == nil {
		t.Fatal("size-mismatched container accepted")
	}
}

func TestWriteContainerSizeMismatch(t *testing.T) {
	dir := t.TempDir()
	key := testKey()
	src := filepath.Join(dir, "src")
	if err := os.WriteFile(src, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	state := Progress{}
	if err := writeContainer(context.Background(), src, filepath.Join(dir, "dst"), key, 99, func(Progress) {}, &state); err == nil {
		t.Fatal("writeContainer accepted a mismatched declared size")
	}
}

type failingCloser struct{ err error }

func (f failingCloser) Close() error { return f.err }

// Regression (CodeQL go/unhandled-writable-file-close): the staged container's
// close error must reach the caller, or a short write on a full/remote disk
// would be committed as a valid container.
func TestCloseWritableKeepsErrors(t *testing.T) {
	closeErr := errors.New("disk full on close")
	if err := closeWritable(failingCloser{closeErr}, nil); !errors.Is(err, closeErr) {
		t.Fatalf("close error lost: %v", err)
	}
	workErr := errors.New("copy failed")
	err := closeWritable(failingCloser{closeErr}, workErr)
	if !errors.Is(err, workErr) || !errors.Is(err, closeErr) {
		t.Fatalf("want both errors joined, got %v", err)
	}
	if err := closeWritable(failingCloser{}, nil); err != nil {
		t.Fatalf("clean close returned %v", err)
	}
}
