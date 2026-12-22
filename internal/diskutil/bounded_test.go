package diskutil

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/boundedfs"
)

func TestBoundedUsage_NearestExistingAncestor(t *testing.T) {
	dir := t.TempDir()
	free, ok := BoundedUsage(filepath.Join(dir, "user", "Movies", "not-yet"))
	if want, _ := Usage(dir); !ok || (free == 0) != (want == 0) {
		t.Fatalf("free = %d ok = %v, want the figure of %s (%d)", free, ok, dir, want)
	}
}

func TestBoundedUsage_UnusableFigures(t *testing.T) {
	hung := make(chan struct{})
	defer close(hung)
	cases := map[string]boundedfs.StatFunc{
		"no capacity reported": func(string) (os.FileInfo, error) { return usageInfo{free: 5}, nil },
		"negative free":        func(string) (os.FileInfo, error) { return usageInfo{free: -1, total: 9}, nil },
		"error":                func(string) (os.FileInfo, error) { return nil, errors.New("stale") },
		"hung mount":           func(string) (os.FileInfo, error) { <-hung; return nil, nil },
	}
	for name, stat := range cases {
		fs := boundedfs.NewWith(50*time.Millisecond, stat, os.Lstat)
		if free, ok := boundedUsage(fs, "/x"); ok {
			t.Errorf("%s: free = %d ok = true, want unknown", name, free)
		}
	}
	full := newUsageFS(func(string) (os.FileInfo, error) { return usageInfo{free: 0, total: 9}, nil })
	if free, ok := boundedUsage(full, "/x"); !ok || free != 0 {
		t.Errorf("a full disk is a known figure: free = %d ok = %v", free, ok)
	}
}

func TestBoundedAllocated_CountsBlocksNotSize(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sparse")
	if err := os.WriteFile(p, make([]byte, 8192), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(p, 64<<20); err != nil {
		t.Fatal(err)
	}
	if n, ok := BoundedAllocated(p); !ok || n >= 64<<20 {
		t.Fatalf("allocated = %d ok = %v, want only the written blocks", n, ok)
	}
	if n, ok := BoundedAllocated(p + ".missing"); !ok || n != 0 {
		t.Fatalf("missing file = %d %v, want 0 true", n, ok)
	}
	if n, ok := BoundedAllocated(filepath.Dir(p)); !ok || n != 0 {
		t.Fatalf("directory = %d %v, want 0 true", n, ok)
	}
	if _, ok := BoundedAllocated(filepath.Join(p, "child")); ok {
		t.Fatal("a failing stat is not an answer")
	}
}

func TestBoundedDevice_IdentifiesTheFilesystem(t *testing.T) {
	dir := t.TempDir()
	a, okA := BoundedDevice(dir)
	b, okB := BoundedDevice(filepath.Join(dir, "user", "not-yet"))
	if !okA || !okB || a != b {
		t.Fatalf("device = %d %v and %d %v, want the same one", a, okA, b, okB)
	}
	if other, ok := BoundedDevice("/proc"); ok && other == a {
		t.Fatal("two filesystems share one identity")
	}
}
