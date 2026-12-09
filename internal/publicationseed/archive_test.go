package publicationseed

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/downloads"
)

// An archived publication's seed is stopped once, while its row, link and
// request are kept (never forgotten, removed or swept); unarchiving it makes
// the next tick re-activate the seed.
func TestTickParksAnArchivedSeed(t *testing.T) {
	r, in, dl, sd := newFakes()
	src := "swarm/" + testHash + "/0"
	dl.rows[10] = &downloads.Download{ID: 10, KeepSeeding: true, InfoHash: testHash,
		FilePath: filepath.Join(driveCopy(t, 5), "movie.mkv"), FileSize: 5}
	sd.pinned[hashOf(t)] = true
	in.links = []Link{{IntentID: "archived", OwnerID: 5, SourcePath: src, Requested: true, DownloadID: 10, Archived: true}}
	in.orphans = []downloads.Download{{ID: 10, UserID: 5, InfoHash: testHash, KeepSeeding: true}}

	r.Tick(context.Background())
	r.Tick(context.Background())
	r.wg.Wait()

	if sd.dropSeed != 1 || sd.pinned[hashOf(t)] || len(sd.ensured) != 0 {
		t.Fatalf("dropSeed=%d pinned=%v ensured=%v, want one stop and no activation", sd.dropSeed, sd.pinned, sd.ensured)
	}
	if len(dl.deleted) != 0 || len(in.forgets) != 0 || len(in.unlinks) != 0 {
		t.Fatalf("deleted=%v forgets=%v unlinks=%v, want the archived seed kept", dl.deleted, in.forgets, in.unlinks)
	}

	in.links[0].Archived = false
	in.orphans = nil
	r.Tick(context.Background())
	r.wg.Wait()
	if !sd.pinned[hashOf(t)] || len(sd.ensured) != 1 {
		t.Fatalf("pinned=%v ensured=%v, want the unarchived seed re-activated", sd.pinned, sd.ensured)
	}
}

// A seed row archived on its own (admin downloads view) parks the link too.
func TestTickParksAnArchivedSeedRow(t *testing.T) {
	r, in, dl, sd := newFakes()
	now := time.Now()
	dl.rows[10] = &downloads.Download{ID: 10, KeepSeeding: true, InfoHash: testHash, ArchivedAt: &now}
	in.links = []Link{{IntentID: "row-archived", OwnerID: 5, SourcePath: "swarm/" + testHash + "/0", Requested: true, DownloadID: 10}}
	r.Tick(context.Background())
	r.wg.Wait()
	if sd.dropSeed != 1 || len(sd.ensured) != 0 || len(dl.deleted) != 0 || len(in.forgets) != 0 {
		t.Fatalf("dropSeed=%d ensured=%v deleted=%v forgets=%v", sd.dropSeed, sd.ensured, dl.deleted, in.forgets)
	}
}

// A torrent another live link seeds is not stopped for an archived one.
func TestTickParkSparesATorrentAnotherLinkSeeds(t *testing.T) {
	r, in, dl, sd := newFakes()
	src := "swarm/" + testHash + "/0"
	dl.rows[10] = &downloads.Download{ID: 10, KeepSeeding: true, InfoHash: testHash,
		FilePath: filepath.Join(driveCopy(t, 5), "movie.mkv"), FileSize: 5}
	sd.relocated[hashOf(t)] = true
	in.links = []Link{
		{IntentID: "archived", OwnerID: 5, SourcePath: src, Requested: true, DownloadID: 10, Archived: true},
		{IntentID: "live", OwnerID: 5, SourcePath: src, Requested: true, DownloadID: 10},
	}
	r.Tick(context.Background())
	r.wg.Wait()
	if sd.dropSeed != 0 || !sd.pinned[hashOf(t)] {
		t.Fatalf("dropSeed=%d pinned=%v, want the shared seed kept", sd.dropSeed, sd.pinned)
	}
}

// A withdrawn request is still released even while archived (the owner's
// explicit stop), and a gone row is still forgotten.
func TestTickArchivedButWithdrawnIsReleased(t *testing.T) {
	r, in, dl, _ := newFakes()
	dl.rows[10] = &downloads.Download{ID: 10, KeepSeeding: true, InfoHash: testHash}
	in.links = []Link{{IntentID: "withdrawn", OwnerID: 5, SourcePath: "swarm/" + testHash + "/0", DownloadID: 10, Archived: true}}
	r.Tick(context.Background())
	if len(dl.deleted) != 1 || len(in.unlinks) != 1 {
		t.Fatalf("deleted=%v unlinks=%v", dl.deleted, in.unlinks)
	}
}
