package watchfolder

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMissingMountScansNothingAndCreatesNothing(t *testing.T) {
	e := newEnv(t)
	if err := os.RemoveAll(e.dir); err != nil {
		t.Fatal(err)
	}
	e.settle()
	if _, err := os.Lstat(e.dir); !os.IsNotExist(err) {
		t.Fatal("a missing torrents/ must never be created")
	}
	// torrents/ as a symlink is refused too.
	real := t.TempDir()
	if err := os.Symlink(real, e.dir); err != nil {
		t.Fatal(err)
	}
	e.settle()
	if entries, _ := os.ReadDir(real); len(entries) != 0 {
		t.Fatalf("nothing may be created through a symlinked root: %v", entries)
	}
}

func TestSymlinksAreNeverFollowed(t *testing.T) {
	e := newEnv(t)
	doc, _ := torrentDoc(t, "Pack", 2)
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "o.torrent"), doc)
	writeFile(t, filepath.Join(outside, "sub", "s.torrent"), doc)
	if err := os.Symlink(filepath.Join(outside, "o.torrent"), filepath.Join(e.dir, "homelab", "link.torrent")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "sub"), filepath.Join(e.dir, "homelab", "linkdir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(e.dir, "drive-link")); err != nil {
		t.Fatal(err)
	}
	e.settle()
	if len(e.rows()) != 0 || len(e.drive) != 0 {
		t.Fatal("nothing behind a symlink may be added")
	}
	for _, p := range []string{"o.torrent", "sub/s.torrent"} {
		if _, err := os.Stat(filepath.Join(outside, p)); err != nil {
			t.Fatalf("outside file %s moved: %v", p, err)
		}
	}
	if !e.exists("homelab/link.torrent") {
		t.Fatal("the link itself stays")
	}
}

// A parent folder swapped for a symlink between the walk and the claim
// cannot make the claim reach outside torrents/.
func TestClaimCannotEscapeThroughASwappedParent(t *testing.T) {
	e := newEnv(t)
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("homelab/Movies/a.torrent", doc)
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "a.torrent"), doc)
	root := openRoot(t, e.dir)
	r, _ := parseRoute("homelab/Movies/a.torrent")
	if err := os.RemoveAll(filepath.Join(e.dir, "homelab", "Movies")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(e.dir, "homelab", "Movies")); err != nil {
		t.Fatal(err)
	}
	if _, err := claim(root, r, "0123456789abcdef"); err == nil {
		t.Fatal("claim through an escaping symlink must fail")
	}
	if _, err := os.Stat(filepath.Join(outside, "a.torrent")); err != nil {
		t.Fatal("the outside file must stay")
	}
}

func TestRestartMidClaimFinishesOnce(t *testing.T) {
	e := newEnv(t)
	doc, _ := torrentDoc(t, "Pack", 2)
	// Crash right after the claim: the file sits in _processing, no ledger row.
	e.drop("_processing/homelab/Movies/0123456789abcdef__a.torrent", doc)
	e.w.Scan(context.Background())
	rows := e.rows()
	if len(rows) != 1 || rows[0].DestSubdir != "Incoming/Movies" || !e.exists(e.today()+"/a.torrent") {
		t.Fatalf("recovered item must be added once: %+v", rows)
	}
	if n := e.lastNotice(); n.title != "Watch folder: added" {
		t.Fatalf("a recovery is not a duplicate: %+v", n)
	}
}

func TestRestartAfterLedgerCommitOnlyMoves(t *testing.T) {
	e := newEnv(t)
	doc, hash := torrentDoc(t, "Pack", 2)
	const tok = "fedcba9876543210"
	p := "_processing/homelab/" + tok + "__a.torrent"
	e.drop(p, doc)
	row := LedgerRow{InfoHash: hash, Destination: "local:/media", Alias: "homelab", Token: tok, ProcessingPath: p, FileName: "a.torrent", OwnerID: 1}
	if _, _, err := e.led.Claim(context.Background(), row, func(string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if err := e.led.Finish(context.Background(), nil, tok, StateAdded, "", 0, 0); err != nil {
		t.Fatal(err)
	}
	e.w.Scan(context.Background())
	if len(e.rows()) != 0 || !e.exists(e.today()+"/a.torrent") || len(e.processing()) != 0 {
		t.Fatal("a final ledger row only redoes the move")
	}
}

func TestBusyClaimWaits(t *testing.T) {
	e := newEnv(t)
	doc, hash := torrentDoc(t, "Pack", 2)
	const other = "1111111111111111"
	livePath := "_processing/homelab/" + other + "__first.torrent"
	e.drop(livePath, doc) // first drop, still in flight
	row := LedgerRow{InfoHash: hash, Destination: "local:/media", Alias: "homelab", Token: other, ProcessingPath: livePath, FileName: "first.torrent", OwnerID: 1}
	if _, _, err := e.led.Claim(context.Background(), row, func(string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	second := "_processing/homelab/2222222222222222__second.torrent"
	e.drop(second, doc)
	r, _ := parseRoute("homelab/second.torrent")
	oc, err := e.w.process(context.Background(), openRoot(t, e.dir), 1, job{path: second, token: "2222222222222222", route: r})
	if oc != nil || err != nil || len(e.rows()) != 0 {
		t.Fatalf("a second drop must wait while the first is in flight: %+v %v", oc, err)
	}
}

func TestUnknownAliasInProcessingFails(t *testing.T) {
	e := newEnv(t)
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("_processing/gone/0123456789abcdef__a.torrent", doc)
	e.drop("_processing/homelab/not-a-claim.torrent", doc)
	e.w.Scan(context.Background())
	if !e.exists("_failed/a.torrent") {
		t.Fatal("an item of a removed alias fails")
	}
	if !e.exists("_processing/homelab/not-a-claim.torrent") {
		t.Fatal("unexpected files in _processing are left alone")
	}
}

func TestScanSkipsWithoutLockOrOwner(t *testing.T) {
	e := newEnv(t)
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("homelab/a.torrent", doc)
	release, ok, err := NewPGLock(e.led.db.Unwrap()).TryLock(context.Background())
	if err != nil || !ok {
		t.Fatal("lock")
	}
	e.settle()
	release()
	if !e.exists("homelab/a.torrent") || e.exists(dirProcessing) {
		t.Fatal("a scan without the lock does nothing")
	}
	e.w.cfg.Owner = func(context.Context) (int, error) { return 0, errBoom }
	e.settle()
	if !e.exists("homelab/a.torrent") {
		t.Fatal("a scan without an owner does nothing")
	}
}

func TestPurgeRunsFromScan(t *testing.T) {
	e := newEnv(t)
	e.drop("_done/2020-01-01/old.torrent", []byte("x"))
	e.w.Scan(context.Background())
	if e.exists("_done/2020-01-01") {
		t.Fatal("old _done folders are purged")
	}
}

func TestStartStop(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Interval = 10 * time.Millisecond })
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("homelab/a.torrent", doc)
	e.w.Start()
	deadline := time.Now().Add(5 * time.Second)
	for len(e.rows()) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	e.w.Stop()
	if len(e.rows()) != 1 {
		t.Fatal("the loop must add the file")
	}
	(&Worker{}).Stop() // never started: no-op
}

func TestNewValidates(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("incomplete config must fail")
	}
}
