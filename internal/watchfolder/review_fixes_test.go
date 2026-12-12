package watchfolder

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationrequest"
)

// A batch whose refusals are not known refusals (transient) stays in
// _processing; a partly refused pack can be retried by dropping it again.
func TestDrivePartialFailureCanBeRetried(t *testing.T) {
	e := newEnv(t)
	calls := 0
	e.driveResult = func(publicationrequest.DirectBatchRequest) (publicationrequest.BatchProgress, error) {
		calls++
		switch calls {
		case 1: // transient per-file error: retried, not recorded
			return publicationrequest.BatchProgress{Total: 3, Done: 3, Created: 2, Failed: 1, FirstError: errBoom}, nil
		case 2: // a known refusal: recorded as added with failures
			return publicationrequest.BatchProgress{Total: 3, Done: 3, Existing: 2, Failed: 1, FirstError: publicationrequest.ErrSource}, nil
		default: // the re-drop fills the missing file
			return publicationrequest.BatchProgress{Total: 3, Done: 3, Existing: 2, Created: 1}, nil
		}
	}
	doc, _ := torrentDoc(t, "Pack", 3)
	e.drop("drive/a.torrent", doc)
	e.settle()
	if calls != 1 || len(e.processing()) != 1 {
		t.Fatalf("transient refusal must stay in _processing (calls %d)", calls)
	}
	e.w.Scan(context.Background())
	if calls != 2 || !e.exists(e.today()+"/a.torrent") || !strings.Contains(e.lastNotice().body, "1 file(s) refused") {
		t.Fatalf("second run must record added with the refusal (calls %d)", calls)
	}
	e.drop("drive/again.torrent", doc)
	e.settle()
	if calls != 3 || !e.exists(e.today()+"/again.torrent") || e.lastNotice().title != "Watch folder: added" {
		t.Fatalf("a partly refused pack must be retried by a re-drop (calls %d)", calls)
	}
}

func TestSymlinkInProcessingIsRemovedAndHiddenFoldersSkipped(t *testing.T) {
	e := newEnv(t)
	doc, _ := torrentDoc(t, "Pack", 2)
	outside := filepath.Join(t.TempDir(), "o.torrent")
	writeFile(t, outside, doc)
	if err := os.MkdirAll(filepath.Join(e.dir, dirProcessing, "homelab"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(e.dir, dirProcessing, "homelab", "0123456789abcdef__l.torrent")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{".recycle", "@eaDir", "#recycle"} {
		e.drop("homelab/"+d+"/x.torrent", doc)
	}
	e.settle()
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatal("a symlink in _processing must be dropped")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal("its target must stay")
	}
	if len(e.rows()) != 0 || !e.exists("homelab/.recycle/x.torrent") {
		t.Fatal("hidden/NAS system folders must be skipped")
	}
}

func TestLocalDestinationResolvedPerItem(t *testing.T) {
	ok := false
	e := newEnv(t, func(c *Config) {
		c.Resolve = func(owner int, base, sub string) (string, string, error) {
			if !ok {
				return "", "", errBoom
			}
			return base + "/real", sub, nil
		}
	})
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("homelab/a.torrent", doc)
	e.settle()
	if !e.exists("_failed/a.torrent") {
		t.Fatal("an unresolvable destination fails")
	}
	ok = true
	e.drop("homelab/b.torrent", doc)
	e.settle()
	if rows := e.rows(); len(rows) != 1 || rows[0].DestBase != "/media/real" {
		t.Fatalf("resolved per item once the owner can: %+v", rows)
	}
}
