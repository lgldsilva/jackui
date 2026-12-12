package watchfolder

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestOrderJobsPutsLocalFirst(t *testing.T) {
	aliases := map[string]Alias{"d": {Kind: "drive"}, "l": {Kind: "local"}}
	jobs := []job{{token: "1", route: Route{Alias: "d"}}, {token: "2", route: Route{Alias: "l"}}, {token: "3", route: Route{Alias: "d"}}, {token: "4", route: Route{Alias: "l"}}}
	got := orderJobs(jobs, aliases)
	var order string
	for _, j := range got {
		order += j.token
	}
	if order != "2413" {
		t.Fatalf("order %s", order)
	}
	if fail(ReasonTooLarge).Error() != "watchfolder: too_large" {
		t.Fatal("itemError text")
	}
}

func TestMoveWithoutHardLinks(t *testing.T) {
	old := linkFile
	linkFile = func(*os.Root, string, string) error { return &os.LinkError{Op: "link", Err: syscall.EPERM} }
	defer func() { linkFile = old }()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "d/a.torrent"), []byte("old"))
	writeFile(t, filepath.Join(dir, "p/a.torrent"), []byte("new"))
	root := openRoot(t, dir)
	got, err := moveNoReplace(root, "p/a.torrent", "d", "a.torrent", "t1")
	if err != nil || got != "d/a.t1.torrent" {
		t.Fatalf("fallback move %q %v", got, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "d/a.torrent")); string(b) != "old" {
		t.Fatal("never overwrite")
	}
	linkFile = func(*os.Root, string, string) error { return syscall.EIO }
	writeFile(t, filepath.Join(dir, "p/b.torrent"), []byte("b"))
	if _, err := moveNoReplace(root, "p/b.torrent", "d", "b.torrent", "t1"); err == nil {
		t.Fatal("an I/O error must surface")
	}
}

func TestScanBudgetStopsStartingItems(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.ScanBudget = time.Millisecond })
	tick := e.now
	e.w.cfg.Now = func() time.Time { tick = tick.Add(time.Second); return tick }
	doc1, _ := torrentDoc(t, "One", 2)
	doc2, _ := torrentDoc(t, "Two", 3)
	e.drop("_processing/homelab/0000000000000001__a.torrent", doc1)
	e.drop("_processing/homelab/0000000000000002__b.torrent", doc2)
	e.w.Scan(context.Background())
	if len(e.rows()) != 0 || len(e.processing()) != 2 {
		t.Fatal("past the budget no item starts; they wait for the next scan")
	}
}

func TestLogOnceIsBounded(t *testing.T) {
	w := &Worker{logged: map[string]bool{}}
	for i := range 1100 {
		w.logOnce(fmt.Sprint(i), "watchfolder test %d", i)
	}
	if len(w.logged) > 1001 {
		t.Fatalf("logged map grew to %d", len(w.logged))
	}
	w.logOnce("0", "again")
}

func TestEnsureReservedFixesModes(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, dirDone), 0o777); err != nil {
		t.Fatal(err)
	}
	w := &Worker{logged: map[string]bool{}}
	if err := w.ensureReserved(openRoot(t, dir)); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, dirDone)); fi.Mode().Perm() != 0o700 {
		t.Fatalf("_done must be owner-only, got %v", fi.Mode())
	}
	writeFile(t, filepath.Join(dir, "x", dirProcessing), []byte("file"))
	if err := w.ensureReserved(openRoot(t, filepath.Join(dir, "x"))); err == nil {
		t.Fatal("a file named _processing must fail")
	}
}
