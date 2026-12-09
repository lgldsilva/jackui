package atreststorage

import (
	"os"
	"path/filepath"
	"testing"
)

// Proves the guarantees declared for withinDir/rejectSymlinkedComponents in
// .github/codeql/extensions/barriers.yml.
func TestWithinDirBarrier(t *testing.T) {
	base := "/mnt/storage"
	cases := []struct {
		sub  string
		want bool
	}{
		{"/mnt/storage/media", true},
		{"/mnt/storage/media/../media2", true},
		{"/mnt/storage", false},
		{"/mnt/storage/../etc", false},
		{"/mnt/storage/media/../../etc/passwd", false},
		{"/etc/passwd", false},
		{"relative/path", false},
	}
	for _, tc := range cases {
		if got := withinDir(base, tc.sub); got != tc.want {
			t.Errorf("withinDir(%q,%q) = %v, want %v", base, tc.sub, got, tc.want)
		}
	}
}

func TestRejectSymlinkedComponents(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(base, "link")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if err := rejectSymlinkedComponents(base, filepath.Join(base, "link", "x")); err == nil {
		t.Fatal("symlinked component accepted")
	}
	if err := rejectSymlinkedComponents(base, filepath.Join(base, "missing", "x")); err != nil {
		t.Fatalf("missing components must be allowed: %v", err)
	}
	if err := rejectSymlinkedComponents(base, filepath.Join(base, "plain")); err != nil {
		t.Fatalf("plain path: %v", err)
	}
}
