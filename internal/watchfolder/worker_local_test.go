package watchfolder

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/downloads"
)

func TestLocalDropIsAddedWholeAndMovedToDone(t *testing.T) {
	e := newEnv(t)
	doc, hash := torrentDoc(t, "Big Pack", 3, "http://tracker.example/announce?passkey=SECRET")
	e.drop("homelab/Movies/pack.torrent", doc)
	e.w.Scan(context.Background())
	if !e.exists("homelab/Movies/pack.torrent") || len(e.rows()) != 0 {
		t.Fatal("first scan must only observe the file")
	}
	e.w.Scan(context.Background())
	rows := e.rows()
	if len(rows) != 1 {
		t.Fatalf("rows %+v", rows)
	}
	r := rows[0]
	if r.InfoHash != hash || r.FileIndex != downloads.FileIndexWholeTorrent || r.Status != downloads.StatusQueued ||
		r.DestBase != "/media" || r.DestSubdir != "Incoming/Movies" || r.UserID != 1 || !strings.Contains(r.Magnet, "tracker.example") {
		t.Fatalf("row %+v", r)
	}
	done := e.today() + "/pack.torrent"
	if !e.exists(done) || e.exists("homelab/Movies/pack.torrent") || len(e.processing()) != 0 {
		t.Fatal("file must end in _done/<today>")
	}
	if fi, _ := os.Stat(filepath.Join(e.dir, done)); fi.Mode().Perm() != 0o600 {
		t.Fatalf("done file mode %v", fi.Mode())
	}
	if e.exists(dirProcessing + "/homelab") {
		t.Fatal("empty mirror folders must be pruned")
	}
	n := e.lastNotice()
	if n.title != "Watch folder: added" || !strings.Contains(n.body, "Big Pack → homelab/Movies") || !strings.Contains(n.body, "3 file(s)") || n.url != "/downloads" {
		t.Fatalf("notice %+v", n)
	}
	if len(e.rec.saved) != 1 || e.rec.saved[0] != hash {
		t.Fatalf("metainfo must be cached first: %v", e.rec.saved)
	}
	row, ok, _ := e.led.ByToken(context.Background(), ledgerTokenFor(t, e, hash))
	if !ok || row.State != StateAdded || row.DownloadID != int64(r.ID) {
		t.Fatalf("ledger %+v", row)
	}
}

func ledgerTokenFor(t *testing.T, e *env, hash string) string {
	t.Helper()
	var tok string
	if err := e.led.db.QueryRowContext(context.Background(), `SELECT claim_token FROM watch_folder_items WHERE info_hash=?`, hash).Scan(&tok); err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestPartialFileWaitsUntilStable(t *testing.T) {
	e := newEnv(t)
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("homelab/p.torrent", doc[:10])
	e.w.Scan(context.Background())
	e.drop("homelab/p.torrent", doc) // still being copied: size changed
	e.w.Scan(context.Background())
	if !e.exists("homelab/p.torrent") || len(e.rows()) != 0 {
		t.Fatal("a file that changed between scans must not be claimed")
	}
	e.w.Scan(context.Background())
	if len(e.rows()) != 1 {
		t.Fatal("once stable it is claimed")
	}
	// An empty file is never claimed.
	e.drop("homelab/empty.torrent", nil)
	e.settle()
	if !e.exists("homelab/empty.torrent") {
		t.Fatal("empty file must wait")
	}
}

func TestIgnoredNamesAreLeftAlone(t *testing.T) {
	e := newEnv(t)
	doc, _ := torrentDoc(t, "Pack", 2)
	ignored := []string{"homelab/a.torrent.part", "homelab/a.tmp", "homelab/a.crdownload", "homelab/a.torrent~",
		"homelab/.hidden.torrent", "homelab/notes.nfo", "loose.torrent", "other/x.torrent"}
	for _, p := range ignored {
		e.drop(p, doc)
	}
	e.settle()
	for _, p := range ignored {
		if !e.exists(p) {
			t.Errorf("%s must be left alone", p)
		}
	}
	if len(e.rows()) != 0 {
		t.Fatal("nothing must be added")
	}
}

func TestDuplicateGoesToDoneFlagged(t *testing.T) {
	e := newEnv(t)
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("homelab/a.torrent", doc)
	e.settle()
	e.drop("homelab/Other/again.torrent", doc)
	e.settle()
	if len(e.rows()) != 1 {
		t.Fatalf("a duplicate must not add a second row: %d", len(e.rows()))
	}
	if !e.exists(e.today() + "/again.duplicate.torrent") {
		t.Fatal("duplicate must land in _done flagged")
	}
	if n := e.lastNotice(); n.title != "Watch folder: already added" {
		t.Fatalf("notice %+v", n)
	}
	// Same name again: never overwrites the first file in _done.
	e.drop("homelab/a.torrent", doc)
	e.settle()
	if !e.exists(e.today()+"/a.torrent") || !e.exists(e.today()+"/a.duplicate.torrent") {
		t.Fatal("both files must be kept")
	}
}

func TestOwnerRowAlreadyThereIsDuplicate(t *testing.T) {
	e := newEnv(t)
	doc, hash := torrentDoc(t, "Pack", 2)
	if _, err := e.store.Create(context.Background(), downloads.Download{UserID: 1, InfoHash: hash, FileIndex: 0, Name: "x", Magnet: "magnet:?xt=urn:btih:" + hash}); err != nil {
		t.Fatal(err)
	}
	e.drop("homelab/a.torrent", doc)
	e.settle()
	if len(e.rows()) != 1 || !e.exists(e.today()+"/a.duplicate.torrent") {
		t.Fatal("an existing owner download makes the drop a duplicate")
	}
	row, _, _ := e.led.ByToken(context.Background(), ledgerTokenFor(t, e, hash))
	if row.State != StateDuplicate {
		t.Fatalf("ledger %+v", row)
	}
}

func TestPausedModifierAddsPaused(t *testing.T) {
	e := newEnv(t)
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("homelab/_paused/Shows/a.torrent", doc)
	e.settle()
	rows := e.rows()
	if len(rows) != 1 || rows[0].Status != downloads.StatusPaused || rows[0].DestSubdir != "Incoming/Shows" {
		t.Fatalf("rows %+v", rows)
	}
	if !strings.Contains(e.lastNotice().body, "paused") {
		t.Fatal("notice must say paused")
	}
}

func TestMagnetDrop(t *testing.T) {
	e := newEnv(t)
	const h = "89abcdef0123456789abcdef0123456789abcdef"
	e.drop("homelab/show.magnet", []byte("magnet:?xt=urn:btih:"+h+"&dn=Show&x.pe=10.0.0.1:6881\r\n"))
	e.settle()
	rows := e.rows()
	if len(rows) != 1 || rows[0].InfoHash != h || strings.Contains(rows[0].Magnet, "x.pe") || len(e.rec.saved) != 0 {
		t.Fatalf("rows %+v saved %v", rows, e.rec.saved)
	}
}

func TestInvalidFilesFailWithANote(t *testing.T) {
	e := newEnv(t)
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("homelab/garbage.torrent", []byte("not bencode"))
	e.drop("homelab/Bad:Name/a.torrent", doc)
	e.drop("homelab/_later/b.torrent", doc)
	e.drop("homelab/1/2/3/4/5/6/7/8/9/c.torrent", doc)
	long := strings.Repeat("n", 210) + ".torrent"
	e.drop("homelab/"+long, doc)
	e.settle()
	for name, reason := range map[string]Reason{
		"garbage.torrent": ReasonInvalidTorrent, "a.torrent": ReasonBadFolderName, "b.torrent": ReasonModifierUnsupported, "c.torrent": ReasonBadFolderName,
	} {
		note, err := os.ReadFile(filepath.Join(e.dir, "_failed", name+errorSuffix))
		if err != nil || !e.exists("_failed/"+name) || !strings.Contains(string(note), string(reason)) {
			t.Errorf("%s: note %q err %v", name, note, err)
		}
	}
	matches, _ := filepath.Glob(filepath.Join(e.dir, "_failed", "nnnn*.torrent"))
	if len(matches) != 1 || len(filepath.Base(matches[0])) > 200 {
		t.Fatalf("long name must fail under a shorter name: %v", matches)
	}
	if len(e.rows()) != 0 || e.lastNotice().title != "Watch folder: failed" {
		t.Fatal("nothing added; failures notified")
	}
	if fi, _ := os.Stat(filepath.Join(e.dir, "_failed")); fi.Mode().Perm() != 0o755 {
		t.Fatalf("_failed keeps torrents/' mode, got %v", fi.Mode())
	}
}

func TestMovingAFailedFileBackRetries(t *testing.T) {
	e := newEnv(t)
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("homelab/a.torrent", doc)
	e.rec.saveErr = errBoom // infra: stays in _processing
	e.settle()
	if len(e.processing()) != 1 || len(e.rows()) != 0 {
		t.Fatal("an infrastructure error must leave the file in _processing")
	}
	e.rec.saveErr = nil
	e.w.Scan(context.Background())
	if len(e.rows()) != 1 || len(e.processing()) != 0 {
		t.Fatal("the next scan recovers it")
	}
}

func TestBadLocalDestinationFails(t *testing.T) {
	e := newEnv(t, func(c *Config) {
		a := c.Aliases["homelab"]
		a.BadDest = true
		c.Aliases["homelab"] = a
	})
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("homelab/a.torrent", doc)
	e.settle()
	if !e.exists("_failed/a.torrent") || len(e.rows()) != 0 {
		t.Fatal("bad destination must fail")
	}
}
