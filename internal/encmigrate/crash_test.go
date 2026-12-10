package encmigrate

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lgldsilva/jackui/internal/atrest"
	"github.com/lgldsilva/jackui/internal/atrestfs"
)

// Crash-injection harness (T044). Every durable step of a migration (each
// chunk, staged write, verification, rename, index and marker update, source
// removal, directory adoption) is a fault point. For every point k the
// harness re-executes this test binary as a migration process that dies with
// os.Exit at the k-th point — no deferred cleanup runs, as in a real crash —
// then checks the crashed tree (every file still readable, as plaintext or as
// a verified container) and runs the migration again to completion (every
// file migrated byte-identically, nothing left behind).
const (
	crashEnv     = "ENCMIGRATE_CRASH_HELPER"
	crashRootEnv = "ENCMIGRATE_CRASH_ROOT"
	crashAtEnv   = "ENCMIGRATE_CRASH_AT"
	crashExit    = 77
	minPoints    = 100
)

// crashLibrary is the deterministic library every crash run starts from: nested
// and unicode names, an empty file, multi-chunk files and an empty directory.
func crashLibrary() map[string][]byte {
	lib := map[string][]byte{
		"empty.bin":                  {},
		"a.txt":                      []byte("alpha"),
		"Filmes/Ação/trailer.mkv":    bytes.Repeat([]byte("ação"), 9000),
		"Filmes/Ação/legenda.srt":    []byte("1\n00:00:01,000 --> 00:00:02,000\nolá\n"),
		"Series/S01/E01.mkv":         patterned(2*chunkSize+12345, 1),
		"Series/S01/E02.mkv":         patterned(chunkSize, 2),
		"Series/S02/notes.md":        []byte("# notes"),
		"Music/日本/曲.flac":            patterned(70<<10, 3),
		"Music/日本/cover.jpg":         patterned(16<<10+1, 4),
		"deep/a/b/c/d/leaf.txt":      []byte("leaf"),
		"deep/a/b/c/d/sibling.txt":   []byte("sibling"),
		"Books/livro com espaço.pdf": patterned(33<<10, 5),
	}
	return lib
}

func patterned(n, seed int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*31 + seed*7 + i>>9)
	}
	return b
}

// seedCrashLibrary writes the library (and an empty directory) under root.
func seedCrashLibrary(t *testing.T, root string) map[string][]byte {
	t.Helper()
	lib := crashLibrary()
	for rel, data := range lib {
		write(t, root, rel, data)
	}
	if err := os.MkdirAll(filepath.Join(root, "Empty", "Nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	return lib
}

// TestCrashHelperProcess is the migration process the harness kills. It does
// nothing in a normal run.
func TestCrashHelperProcess(t *testing.T) {
	if os.Getenv(crashEnv) != "1" {
		return
	}
	at, err := strconv.Atoi(os.Getenv(crashAtEnv))
	if err != nil {
		t.Fatal(err)
	}
	root := os.Getenv(crashRootEnv)
	var n int
	defer installFaults(func(point string) {
		if n++; n == at {
			fmt.Printf("crash at %d (%s)\n", n, point)
			os.Exit(crashExit) // no deferred cleanup: a real crash
		}
	})()
	ns, err := atrestfs.Open(root, testKey())
	if err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), ns, root, testKey(), nil); err != nil {
		t.Fatalf("helper run: %v", err)
	}
}

// countFaultPoints runs a clean migration of the library in-process and
// returns the ordered fault points it passes.
func countFaultPoints(t *testing.T) []string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "count")
	seedCrashLibrary(t, root)
	var points []string
	restore := installFaults(func(p string) { points = append(points, p) })
	defer restore()
	if err := Run(context.Background(), mustNS(t, root, testKey()), root, testKey(), nil); err != nil {
		t.Fatal(err)
	}
	return points
}

func TestCrashInjectionEveryDurableStep(t *testing.T) {
	if testing.Short() {
		t.Skip("crash harness re-executes the test binary once per fault point")
	}
	// The resume stands for a later run (a takeover waits a lease TTL, a
	// restart longer): the killed run's staging has aged past the grace.
	noStagingGrace(t)
	points := countFaultPoints(t)
	if len(points) < minPoints {
		t.Fatalf("only %d fault points; the harness needs ≥ %d", len(points), minPoints)
	}
	kinds := map[string]int{}
	for _, p := range points {
		kinds[p]++
	}
	t.Logf("%d fault points: %v", len(points), kinds)
	var corrupt, lost atomic.Int64
	// Sequential on purpose: each point holds a library copy (on tmpfs when
	// available) and the work is I/O-bound, so parallel runs only contend.
	t.Run("points", func(t *testing.T) {
		for k := 1; k <= len(points); k++ {
			point := points[k-1]
			t.Run(fmt.Sprintf("%03d-%s", k, point), func(t *testing.T) {
				c, l := crashAndRecover(t, k, point)
				corrupt.Add(int64(c))
				lost.Add(int64(l))
			})
		}
	})
	if corrupt.Load() != 0 || lost.Load() != 0 {
		t.Fatalf("%d interruption points: %d corrupt, %d lost", len(points), corrupt.Load(), lost.Load())
	}
	t.Logf("%d interruption points: 0 corrupt, 0 lost", len(points))
}

// crashAndRecover kills a migration at point k, checks the crashed tree,
// resumes it and checks the result. It returns the corrupt and lost counts.
func crashAndRecover(t *testing.T, k int, point string) (corrupt, lost int) {
	t.Helper()
	root := filepath.Join(crashTempDir(t), "lib")
	lib := seedCrashLibrary(t, root)
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashHelperProcess$", "-test.count=1") // #nosec G204 -- the test binary itself
	cmd.Env = append(os.Environ(), crashEnv+"=1", crashRootEnv+"="+root, crashAtEnv+"="+strconv.Itoa(k))
	out, err := cmd.CombinedOutput()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != crashExit {
		t.Fatalf("point %d (%s): helper did not crash there: %v\n%s", k, point, err, out)
	}
	c, l := checkTree(t, root, lib, fmt.Sprintf("after crash at %d (%s)", k, point))
	corrupt, lost = corrupt+c, lost+l
	if err := Run(context.Background(), mustNS(t, root, testKey()), root, testKey(), nil); err != nil {
		t.Errorf("point %d (%s): resume failed: %v", k, point, err)
		return corrupt + 1, lost
	}
	c, l = checkTree(t, root, lib, fmt.Sprintf("after resume from %d (%s)", k, point))
	corrupt, lost = corrupt+c, lost+l
	if left := plaintextOrStaging(t, root); len(left) > 0 {
		t.Errorf("point %d (%s): left behind after resume: %v", k, point, left)
		corrupt++
	}
	return corrupt, lost
}

// crashTempDir prefers tmpfs: a process crash does not depend on fsync
// durability, and a disk-backed TempDir makes every point pay for the fsyncs
// of the marker and index writes.
func crashTempDir(t *testing.T) string {
	t.Helper()
	if dir, err := os.MkdirTemp("/dev/shm", "encmigrate-crash-"); err == nil {
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		return dir
	}
	return t.TempDir()
}

// checkTree reads every library file through the namespace: a migrated file
// must decrypt to the original bytes, an unmigrated one must still be the
// original plaintext.
func checkTree(t *testing.T, root string, lib map[string][]byte, when string) (corrupt, lost int) {
	t.Helper()
	ns := mustNS(t, root, testKey())
	for rel, want := range lib {
		got, err := readThrough(ns, rel)
		switch {
		case err != nil:
			t.Errorf("%s: %s lost: %v", when, rel, err)
			lost++
		case !bytes.Equal(got, want):
			t.Errorf("%s: %s corrupt (%d bytes, want %d)", when, rel, len(got), len(want))
			corrupt++
		}
	}
	return corrupt, lost
}

// readThrough resolves rel and returns its plaintext, decrypting a container.
func readThrough(ns *atrestfs.Namespace, rel string) ([]byte, error) {
	path, err := ns.Resolve(rel)
	if err != nil {
		return nil, err
	}
	enc, _, err := isContainer(path)
	if err != nil {
		return nil, err
	}
	if !enc {
		return os.ReadFile(path)
	}
	return decryptFile(path, testKey())
}

// decryptFile returns a container's plaintext.
func decryptFile(path string, key []byte) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw := make([]byte, atrest.HeaderSize)
	if _, err := io.ReadFull(f, raw); err != nil {
		return nil, err
	}
	h, err := atrest.ParseHeader(raw)
	if err != nil {
		return nil, err
	}
	fileKey, err := atrest.UnwrapFileKey(raw, key)
	if err != nil {
		return nil, err
	}
	rs := atrest.NewReadSeeker(f, h, fileKey, nil)
	defer rs.Close()
	return io.ReadAll(rs)
}

// plaintextOrStaging lists plaintext files and staging leftovers under root.
func plaintextOrStaging(t *testing.T, root string) []string {
	t.Helper()
	var left []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if strings.Contains(d.Name(), ".migrating-") {
			left = append(left, path)
			return nil
		}
		if skipEntry(d.Name()) {
			return nil
		}
		if enc, _, cerr := isContainer(path); cerr != nil || !enc {
			left = append(left, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return left
}
