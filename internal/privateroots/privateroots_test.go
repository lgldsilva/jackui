package privateroots

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func TestSetJudgesPaths(t *testing.T) {
	s := &Set{}
	if !s.Empty() || s.Holds("/x") || s.Reaches("/x") || s.Above("/") {
		t.Fatal("the zero value must hold nothing")
	}
	s.Replace([]string{"/mnt/privado/", "relative", "/mnt/privado"})
	for path, want := range map[string]string{
		"/mnt/privado": "", "/mnt/privado/ana": "ana", "/mnt/privado/ana/x/y": "ana", "/mnt/privado/./ana/../bia/z": "bia",
	} {
		if folder, ok := s.Folder(path); !ok || folder != want {
			t.Errorf("Folder(%q) = %q, %v; want %q, true", path, folder, ok, want)
		}
	}
	for _, path := range []string{"/mnt", "/mnt/privado2/x", "/", "mnt/privado"} {
		if s.Holds(path) || s.Is(path) {
			t.Errorf("%q must not be private", path)
		}
	}
	if !s.Is("/mnt/privado/") || s.Is("/mnt/privado/ana") {
		t.Error("only the root is the root")
	}
	if !s.Above("/mnt") || !s.Above("/") || s.Above("/mnt/privado") || s.Above("/mnt/privado/ana") {
		t.Error("Above: strictly over a root")
	}
	s.Replace([]string{"/"})
	if folder, ok := s.Folder("/any/file"); !ok || folder != "any" || !s.Reaches("/any") {
		t.Error("the root / makes everything private")
	}
}

func TestReachesFollowsLinks(t *testing.T) {
	base := t.TempDir()
	root, link := filepath.Join(base, "real/privado"), filepath.Join(base, "alias")
	if err := os.MkdirAll(filepath.Join(root, "ana"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "real"), link); err != nil {
		t.Fatal(err)
	}
	s := &Set{}
	s.Replace([]string{root})
	for path, want := range map[string]bool{
		filepath.Join(link, "privado/ana"):         true,
		filepath.Join(link, "privado/new/missing"): true,
		filepath.Join(link, "other/missing"):       false,
		link:                                       false,
	} {
		if s.Reaches(path) != want {
			t.Errorf("Reaches(%q) = %v, want %v", path, !want, want)
		}
	}
	s.Replace([]string{filepath.Join(link, "privado")}) // configured through the link
	if !s.Holds(filepath.Join(root, "ana")) {
		t.Error("the real path of a root is private too")
	}
}

func TestReplaceTellsOnlyChanges(t *testing.T) {
	s, calls := &Set{}, 0
	s.OnChange(func() { calls++; s.Empty() }) // may read the set
	s.Replace([]string{"/a"})
	s.Replace([]string{"/a"})
	s.Replace(nil)
	if calls != 2 {
		t.Errorf("hook ran %d times, want 2", calls)
	}
}

func TestStartFailsClosedThenRecovers(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	if _, err := db.Exec(`INSERT INTO publication_private_roots (path, folder_id) VALUES ('/mnt/privado', 'f')`); err != nil {
		t.Fatal(err)
	}
	gone, stop := context.WithCancel(t.Context())
	stop()
	s := &Set{}
	s.Start(gone, db)
	if !s.Holds("/etc") {
		t.Fatal("a first read that failed must close everything")
	}
	if err := s.Load(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if s.Holds("/etc") || !s.Holds("/mnt/privado/ana") {
		t.Fatal("a good read must leave only the real roots")
	}
	if err := s.Load(gone, db); err == nil || !s.Holds("/mnt/privado/ana") {
		t.Fatalf("a later failure (%v) must keep the last roots", err)
	}
}

func TestStartRefreshes(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	s := &Set{every: 10 * time.Millisecond}
	s.Start(t.Context(), db)
	if !s.Empty() {
		t.Fatal("nothing is private yet")
	}
	if _, err := db.Exec(`INSERT INTO publication_private_roots (path, folder_id) VALUES ('/mnt/privado', 'f')`); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); !s.Is("/mnt/privado"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the new root was never read")
		}
	}
}
