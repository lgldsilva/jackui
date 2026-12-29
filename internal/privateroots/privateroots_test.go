package privateroots

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func reaches(t *testing.T, s *Set, path string) bool {
	t.Helper()
	ok, err := s.Reaches(path)
	if err != nil {
		t.Fatalf("Reaches(%q): %v", path, err)
	}
	return ok
}

func TestSetJudgesPaths(t *testing.T) {
	s := &Set{}
	if !s.Empty() || s.Holds("/x") || reaches(t, s, "/x") || s.Above("/") {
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
	if folder, ok := s.Folder("/any/file"); !ok || folder != "any" || !reaches(t, s, "/any") {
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
		if reaches(t, s, path) != want {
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

func TestStaysInOneFolder(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"ana/own", "bia"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{"ana/bia": "../bia", "ana/me": "own", "ana/out": t.TempDir()} {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	s := &Set{}
	s.Replace([]string{root})
	for path, want := range map[string]bool{"": true, "ana": true, "ana/me/x": true, "ana/missing/x": true, "ana/bia": false, "ana/bia/x": false, "ana/out/x": false} {
		if ok, err := s.Stays(filepath.Join(root, path)); ok != want || err != nil {
			t.Errorf("Stays(%q) = %v, %v; want %v", path, ok, err, want)
		}
	}
}

// A mount that stopped answering: one goroutine per path however often it is
// asked, a refusal instead of a wait, and the known target stays private.
func TestHungMount(t *testing.T) {
	release := make(chan struct{})
	var hung atomic.Bool
	var calls atomic.Int32
	s := &Set{links: links{timeout: 20 * time.Millisecond, eval: func(p string) (string, error) {
		if hung.Load() {
			calls.Add(1)
			<-release
		}
		return strings.Replace(p, "/link", "/real", 1), nil
	}}}
	s.Replace([]string{"/link"})
	hung.Store(true)
	for range 50 {
		s.Replace([]string{"/link"})
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("%d resolutions of one hung path, want 1", n)
	}
	if !s.Holds("/real/ana") {
		t.Error("the target known before the hang must stay private")
	}
	if ok, err := s.Reaches("/disk"); ok || !errors.Is(err, ErrTimeout) {
		t.Errorf("Reaches = %v, %v; want ErrTimeout", ok, err)
	}
	if ok, err := s.Stays("/link/ana/x"); ok || !errors.Is(err, ErrTimeout) {
		t.Errorf("Stays = %v, %v; want ErrTimeout", ok, err)
	}
	hung.Store(false)
	close(release)
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, err := s.Reaches("/disk"); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the mount answers again and the path is still refused")
		}
	}
}

func TestRootNotCreatedYetBehindALink(t *testing.T) {
	base := t.TempDir()
	if err := os.Symlink(base, filepath.Join(base, "alias")); err != nil {
		t.Fatal(err)
	}
	s := &Set{}
	s.Replace([]string{filepath.Join(base, "alias", "privado")})
	if !s.Holds(filepath.Join(base, "privado", "ana")) {
		t.Error("the real path must be private before the folder exists")
	}
}

func TestAboveRefusesInconclusiveResolution(t *testing.T) {
	s := &Set{}
	s.Replace([]string{t.TempDir()})
	s.links.eval = func(path string) (string, error) {
		if path == "/alias/media" {
			return "", os.ErrPermission
		}
		return path, nil
	}
	if !s.Above("/alias/media") {
		t.Error("cannot rule out a private descendant")
	}
}

func TestSkipRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "privado")
	if err := os.MkdirAll(filepath.Join(root, "ana"), 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	s := &Set{}
	if s.SkipRoot(root) {
		t.Error("nothing is private yet")
	}
	s.Replace([]string{root})
	for path, want := range map[string]bool{
		root:                        true,
		alias:                       true,
		filepath.Join(base, "gone"): true, // nobody can tell
		base:                        false,
		filepath.Join(root, "ana"):  false, // reached through its own mount
		filepath.Join(alias, "ana"): false,
	} {
		if got := s.SkipRoot(path); got != want {
			t.Errorf("SkipRoot(%q) = %v, want %v", path, got, want)
		}
	}
}
