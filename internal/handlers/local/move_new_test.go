package local

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/transfer"
)

// Something reached the destination first: it stays, and so does the source, even
// when both have the same size (what a resumed copy takes as copied).
func TestMoveNewPathJob_NeverReplaces(t *testing.T) {
	for _, kind := range []string{"file", "folder"} {
		for name, move := range map[string]func(src, dst string, st os.FileInfo) error{
			"rename": func(src, dst string, st os.FileInfo) error { return MoveNewPathJob(src, dst, st, nil, 1, 1) },
			"copy to another disk": func(src, dst string, st os.FileInfo) error {
				return copyNew(src, dst, st, nil)
			},
			"filesystem without the atomic rename": func(src, dst string, _ os.FileInfo) error { return taken(renameAbsent(src, dst)) },
		} {
			t.Run(kind+", "+name, func(t *testing.T) {
				src, dst := filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "a")
				file := func(p string) string { return p }
				if kind == "folder" {
					file = func(p string) string { return filepath.Join(p, "one.mkv") }
					if err := errors.Join(os.Mkdir(src, 0o755), os.Mkdir(dst, 0o755)); err != nil {
						t.Fatal(err)
					}
				}
				writeFile(t, file(src), []byte("mine"))
				writeFile(t, file(dst), []byte("them"))
				st, err := os.Stat(src)
				if err != nil {
					t.Fatal(err)
				}
				if err := move(src, dst, st); !errors.Is(err, ErrMoveDestTaken) {
					t.Errorf("err = %v, want %v", err, ErrMoveDestTaken)
				}
				for path, want := range map[string]string{file(src): "mine", file(dst): "them"} {
					if got, err := os.ReadFile(path); err != nil || string(got) != want {
						t.Errorf("%s = %q, %v; want %q", path, got, err, want)
					}
				}
			})
		}
	}
}

func TestMoveNewPathJob_MovesToAFreePlace(t *testing.T) {
	for name, move := range map[string]func(src, dst string, st os.FileInfo) error{
		"rename": func(src, dst string, st os.FileInfo) error { return MoveNewPathJob(src, dst, st, nil, 1, 1) },
		"copy":   func(src, dst string, st os.FileInfo) error { return copyNew(src, dst, st, nil) },
		"plain":  func(src, dst string, _ os.FileInfo) error { return renameAbsent(src, dst) },
	} {
		src, dst := filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "a")
		if err := os.Mkdir(src, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(src, "one.mkv"), []byte("mine"))
		st, err := os.Stat(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := move(src, dst, st); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got, err := os.ReadFile(filepath.Join(dst, "one.mkv")); err != nil || string(got) != "mine" {
			t.Errorf("%s: %q, %v", name, got, err)
		}
		if _, err := os.Stat(src); !os.IsNotExist(err) {
			t.Errorf("%s: the source stayed: %v", name, err)
		}
	}
}

// Canceled before anything moved: nothing does.
func TestMovePathJob_CanceledMovesNothing(t *testing.T) {
	src := filepath.Join(t.TempDir(), "a")
	writeFile(t, src, []byte("x"))
	st, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	tr := transfer.New()
	job := tr.StartFor(1, "test", "move", 1, 1)
	if !tr.Cancel(job.ID(), 1, false) {
		t.Fatal("not canceled")
	}
	if err := MovePathJob(src, src+".new", st, job, 1, 1); !errors.Is(err, ErrMoveCanceled) {
		t.Errorf("err = %v, want %v", err, ErrMoveCanceled)
	}
	if _, err := os.Stat(src); err != nil {
		t.Errorf("the source moved: %v", err)
	}
}
