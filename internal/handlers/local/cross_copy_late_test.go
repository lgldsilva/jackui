package local

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

// whileReading runs do once the copy of name has begun, before its first byte.
func whileReading(t *testing.T, name string, do func() error) {
	t.Helper()
	old := openSource
	t.Cleanup(func() { openSource = old })
	openSource = func(opened string) (io.ReadCloser, error) {
		file, err := old(opened)
		if err != nil || opened != name {
			return file, err
		}
		return &interrupted{ReadCloser: file, do: do}, nil
	}
}

type interrupted struct {
	io.ReadCloser
	do func() error
}

func (r *interrupted) Read(p []byte) (int, error) {
	if do := r.do; do != nil {
		r.do = nil
		if err := do(); err != nil {
			return 0, err
		}
	}
	return r.ReadCloser.Read(p)
}

// A download may finish inside a folder while it is copied to another disk: it
// was not copied, so it must not go away with the folder.
func TestCrossCopyKeepsWhatArrivedMeanwhile(t *testing.T) {
	src, dst := filepath.Join(t.TempDir(), "show"), filepath.Join(t.TempDir(), "show")
	sub := filepath.Join(src, "s01")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	first, late := filepath.Join(sub, "e01"), filepath.Join(sub, "e02")
	if err := os.WriteFile(first, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	whileReading(t, first, func() error { return os.WriteFile(late, []byte("late"), 0o600) })
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := copyDirAndRemove(src, dst, info); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dst, "s01", "e01")); err != nil || string(got) != "first" {
		t.Errorf("moved file = %q, %v", got, err)
	}
	if got, err := os.ReadFile(late); err != nil || string(got) != "late" {
		t.Errorf("late file = %q, %v", got, err)
	}
	if _, err := os.Lstat(first); !os.IsNotExist(err) {
		t.Errorf("the moved file stayed behind: %v", err)
	}
}
