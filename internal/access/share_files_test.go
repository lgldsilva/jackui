package access

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpenBelowNeverClimbsOutOfItsBase(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "inside")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "outside.mkv"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, relative := range []string{"..", "../outside.mkv", ".", "a//b"} {
		base, err := os.Open(inside)
		if err != nil {
			t.Fatal(err)
		}
		got, err := openBelow(base, relative, false)
		if err == nil {
			_ = got.Close()
			t.Errorf("openBelow(%q) opened %s", relative, got.Name())
		}
	}
}
