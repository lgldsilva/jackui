package diskutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveEmptyDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "dir")
	file := filepath.Join(dir, "file")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir, file} {
		if err := RemoveEmptyDir(p); err == nil {
			t.Errorf("%s: removed", p)
		}
	}
	if err := os.Remove(file); err != nil {
		t.Fatalf("the file is gone: %v", err)
	}
	if err := RemoveEmptyDir(dir); err != nil {
		t.Error(err)
	}
}
