package local

import (
	"os"
	"path/filepath"
	"testing"
)

// The guarantee behind the CodeQL barrier: what is returned is below the root, links
// followed, and a refusal returns nothing. A link within the root, or the root being
// one itself, is no way out.
func TestStaysInside(t *testing.T) {
	root := t.TempDir()
	real, outside, alias := filepath.Join(root, "real"), filepath.Join(root, "outside"), filepath.Join(root, "alias")
	for _, dir := range []string{filepath.Join(real, "disk"), outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{alias: real, filepath.Join(real, "in"): filepath.Join(real, "disk"), filepath.Join(real, "out"): outside} {
		if err := os.Symlink(target, name); err != nil {
			t.Skipf("no links here: %v", err)
		}
	}
	for path, ok := range map[string]bool{"new/x": true, "in/x": true, "out/x": false, "../outside/x": false} {
		for _, base := range []string{real, alias + "/"} {
			asked, want := base+"/./"+path, ""
			if ok {
				want = filepath.Join(base, path)
			}
			if got, err := StaysInside(asked, base); got != want || (err == nil) != ok {
				t.Errorf("%s = %q, %v; want %q", asked, got, err, want)
			}
		}
	}
}
