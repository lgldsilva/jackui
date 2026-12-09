package encmigrate

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/atrest"
)

// buildContainer writes data as a valid container at path under key.
func buildContainer(t *testing.T, path string, data []byte, key []byte) {
	t.Helper()
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	w, err := atrest.Create(out, int64(len(data)), key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > 0 {
		if _, err := w.WriteAt(data, 0); err != nil {
			t.Fatal(err)
		}
		if err := w.SealRange(0, int64(len(data))); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

// denyAccess removes all permissions from path for the test and skips when
// they are not enforced (root).
func denyAccess(t *testing.T, path string) {
	t.Helper()
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o755) })
	if f, err := os.Open(path); err == nil {
		_ = f.Close()
		t.Skip("permissions are not enforced (running as root?)")
	}
}

func TestRunRefusesNilNamespaceAndCanceledContext(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	key := testKey()
	if err := Run(context.Background(), nil, root, key, nil); err == nil {
		t.Fatal("nil namespace accepted")
	}
	write(t, root, "a.bin", []byte("data"))
	ns := mustNS(t, root, key)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Run(ctx, ns, root, key, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run with a canceled context = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "a.bin")); err != nil {
		t.Fatalf("source touched by a canceled run: %v", err)
	}
}

func TestRunFailsOnMissingRootAndUnreadableFile(t *testing.T) {
	key := testKey()
	ns := mustNS(t, filepath.Join(t.TempDir(), "ns"), key)
	if err := Run(context.Background(), ns, filepath.Join(t.TempDir(), "absent"), key, nil); err == nil {
		t.Fatal("missing root accepted")
	}
	root := filepath.Join(t.TempDir(), "Media")
	write(t, root, "locked.bin", []byte("secret"))
	denyAccess(t, filepath.Join(root, "locked.bin"))
	if err := Run(context.Background(), mustNS(t, root, key), root, key, nil); err == nil {
		t.Fatal("an unreadable source was skipped silently")
	}
}

func TestRunOneBadFileDoesNotStrandTheRest(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	key := testKey()
	ns := mustNS(t, root, key)
	write(t, root, "a-bad.bin", []byte("plaintext"))
	write(t, root, "b-good.bin", []byte("good bytes"))
	// A committed container of another size makes a-bad.bin unmigratable.
	disk, err := ns.EnsureFile("a-bad.bin")
	if err != nil {
		t.Fatal(err)
	}
	buildContainer(t, disk, []byte("x"), key)
	var last Progress
	err = Run(context.Background(), ns, root, key, func(p Progress) { last = p })
	if err == nil || !strings.Contains(err.Error(), "a-bad.bin") {
		t.Fatalf("Run = %v, want the a-bad.bin failure", err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "a-bad.bin")); string(b) != "plaintext" {
		t.Fatalf("failed file's source = %q", b)
	}
	if got := readDecrypted(t, ns, key, "b-good.bin"); string(got) != "good bytes" {
		t.Fatalf("good file = %q", got)
	}
	if last.Current != "" {
		t.Fatalf("final progress still names %q", last.Current)
	}
}

func TestRunMigratesEmptyFileAndIgnoresSymlinks(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	key := testKey()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	write(t, root, "empty.bin", nil)
	if err := os.Symlink(outside, filepath.Join(root, "link.txt")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if err := Run(context.Background(), mustNS(t, root, key), root, key, nil); err != nil {
		t.Fatal(err)
	}
	if got := readDecrypted(t, mustNS(t, root, key), key, "empty.bin"); len(got) != 0 {
		t.Fatalf("empty file decrypts to %q", got)
	}
	if st, err := os.Lstat(filepath.Join(root, "link.txt")); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink was touched: %v", err)
	}
	if b, _ := os.ReadFile(outside); string(b) != "outside" {
		t.Fatal("data behind the symlink was modified")
	}
}

func TestRunWithUnusableKeyKeepsSources(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Media")
	write(t, root, "a.bin", []byte("data"))
	ns := mustNS(t, root, testKey())
	if err := Run(context.Background(), ns, root, []byte("short"), nil); err == nil {
		t.Fatal("a short key migrated files")
	}
	if b, err := os.ReadFile(filepath.Join(root, "a.bin")); err != nil || string(b) != "data" {
		t.Fatalf("source damaged by a failed run: %q, %v", b, err)
	}
	if left := stagingLeftovers(t, root); left != 0 {
		t.Fatalf("%d staging files left behind", left)
	}
}

func stagingLeftovers(t *testing.T, root string) int {
	t.Helper()
	n := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && strings.Contains(d.Name(), ".migrating-") {
			n++
		}
		return nil
	})
	return n
}
