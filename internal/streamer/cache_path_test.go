package streamer

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInCache(t *testing.T) {
	root := t.TempDir()
	cache := filepath.Join(root, "cache")
	for _, p := range []string{"cache/Pack/a.mkv", "library/a.mkv", "cache-other/a.mkv"} {
		abs := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(cache, filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	s := &Streamer{cfg: Config{DataDir: cache}}
	for p, want := range map[string]bool{
		"cache/Pack/a.mkv": true, "alias/Pack/a.mkv": true, "cache/gone.mkv": true,
		"library/a.mkv": false, "cache-other/a.mkv": false,
	} {
		if got := s.InCache(filepath.Join(root, p)); got != want {
			t.Errorf("InCache(%s) = %v", p, got)
		}
	}
	for name, s := range map[string]*Streamer{"none": nil, "unset": {}, "missing": {cfg: Config{DataDir: filepath.Join(root, "no")}}} {
		if s.InCache(filepath.Join(root, "library/a.mkv")) {
			t.Errorf("%s: no cache holds it", name)
		}
	}
}
