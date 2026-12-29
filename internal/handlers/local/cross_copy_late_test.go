package local

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// A download may finish inside a folder while it is copied to another disk: it
// was not copied, so it must not go away with the folder.
func TestCrossCopyKeepsWhatArrivedMeanwhile(t *testing.T) {
	src, dst := filepath.Join(t.TempDir(), "show"), filepath.Join(t.TempDir(), "show")
	sub := filepath.Join(src, "s01")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	// The copy waits on this pipe, so the late file always arrives midway.
	pipe, late := filepath.Join(sub, "e01"), filepath.Join(sub, "e02")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Skip("no named pipes here:", err)
	}
	wrote := make(chan error, 1)
	go func() {
		w, err := os.OpenFile(pipe, os.O_WRONLY, 0)
		if err == nil {
			err = os.WriteFile(late, []byte("late"), 0o600)
			_, _ = w.WriteString("first")
			_ = w.Close()
		}
		wrote <- err
	}()
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := copyDirAndRemove(src, dst, info); err != nil {
		t.Fatal(err)
	}
	if err := <-wrote; err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dst, "s01", "e01")); err != nil || string(got) != "first" {
		t.Errorf("moved file = %q, %v", got, err)
	}
	if got, err := os.ReadFile(late); err != nil || string(got) != "late" {
		t.Errorf("late file = %q, %v", got, err)
	}
	if _, err := os.Lstat(pipe); !os.IsNotExist(err) {
		t.Errorf("the moved file stayed behind: %v", err)
	}
}
