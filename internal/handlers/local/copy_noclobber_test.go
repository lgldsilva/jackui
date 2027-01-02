//go:build unix

package local

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// A file that reaches the destination WHILE a copy runs (an upload, a local
// move) is not replaced by the final rename, and the source stays. The source
// is a pipe, so the copy is known to be running when the file appears.
func TestCopyNeverReplacesAFileThatAppeared(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src.mkv"), filepath.Join(dir, "dst.mkv")
	if err := syscall.Mkfifo(src, 0o600); err != nil {
		t.Skipf("no named pipes here: %v", err)
	}
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	wrote := make(chan error, 1)
	go func() {
		pipe, err := os.OpenFile(src, os.O_WRONLY, 0) // returns once the copy reads
		if err == nil {
			err = os.WriteFile(dst, []byte("someone else"), 0o600)
			_, werr := pipe.WriteString("the movie")
			err = errors.Join(err, werr, pipe.Close())
		}
		wrote <- err
	}()
	if err := copyFileAndRemove(src, dst, info); !errors.Is(err, os.ErrExist) {
		t.Fatalf("err = %v, want already exists", err)
	}
	if err := <-wrote; err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "someone else" {
		t.Errorf("destination = %q, %v", got, err)
	}
	if _, err := os.Lstat(src); err != nil {
		t.Errorf("source: %v", err)
	}
	if _, err := os.Stat(scratchPath(src, dst)); !os.IsNotExist(err) {
		t.Errorf("scratch file left behind: %v", err)
	}
}

// The same inside a folder: only what was at the destination BEFORE the move
// started is a leftover of an interrupted one.
func TestFolderCopyNeverReplacesAFileThatAppeared(t *testing.T) {
	for name, arrived := range map[string]string{"other size": "someone else's upload", "same size": "other"} {
		t.Run(name, func(t *testing.T) {
			src, dst := t.TempDir(), filepath.Join(t.TempDir(), "show")
			first, second := filepath.Join(src, "a.mkv"), filepath.Join(src, "b.mkv")
			if err := os.WriteFile(first, []byte("first"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(second, []byte("mine!"), 0o600); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(src)
			if err != nil {
				t.Fatal(err)
			}
			whileReading(t, first, func() error { return os.WriteFile(filepath.Join(dst, "b.mkv"), []byte(arrived), 0o600) })
			if err := copyDirAndRemove(src, dst, info); !errors.Is(err, os.ErrExist) {
				t.Fatalf("err = %v, want already exists", err)
			}
			if got, err := os.ReadFile(filepath.Join(dst, "b.mkv")); err != nil || string(got) != arrived {
				t.Errorf("destination = %q, %v", got, err)
			}
			if got, err := os.ReadFile(second); err != nil || string(got) != "mine!" {
				t.Errorf("source = %q, %v", got, err)
			}
		})
	}
}

// A resumed move never replaces what differs at the destination: a copy gets its
// name there only once it is whole, so that is no leftover.
func TestFolderCopyRefusesWhatDiffers(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	bodies := map[string]string{filepath.Join(src, "a.mkv"): "whole", filepath.Join(dst, "a.mkv"): "wh"}
	for path, body := range bodies {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := copyDirAndRemove(src, dst, info); !errors.Is(err, ErrMoveDestTaken) {
		t.Errorf("err = %v, want %v", err, ErrMoveDestTaken)
	}
	for path, body := range bodies {
		if got, err := os.ReadFile(path); err != nil || string(got) != body {
			t.Errorf("%s = %q, %v", path, got, err)
		}
	}
}
