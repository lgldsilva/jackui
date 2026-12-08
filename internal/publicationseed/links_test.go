package publicationseed

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/downloads"
)

func TestTickReconcilesLinks(t *testing.T) {
	r, in, dl, sd := newFakes()
	root := driveCopy(t, 5)
	file := filepath.Join(root, "movie.mkv")
	src := "swarm/" + testHash + "/0"
	other := "swarm/" + strings.Repeat("cd", 20) + "/0"
	dl.rows[10] = &downloads.Download{ID: 10, KeepSeeding: true, InfoHash: strings.Repeat("cd", 20)}
	dl.rows[11] = &downloads.Download{ID: 11, KeepSeeding: true, InfoHash: testHash, FilePath: file, FileSize: 5}
	dl.rows[12] = &downloads.Download{ID: 12} // the owner's own download
	in.links = []Link{
		{IntentID: "stopped", OwnerID: 5, SourcePath: other, DownloadID: 10},
		{IntentID: "kept", OwnerID: 5, SourcePath: src, Requested: true, DownloadID: 11},
		{IntentID: "removed", OwnerID: 5, SourcePath: src, Requested: true, DownloadID: 99},
		{IntentID: "own", OwnerID: 5, SourcePath: other, DownloadID: 12},
		{IntentID: "garbage", OwnerID: 5, SourcePath: "swarm/x/1", DownloadID: 13},
	}
	r.Tick(context.Background())
	r.wg.Wait()

	if strings.Join(in.unlinks, ",") != "stopped,removed+clear,own" {
		t.Fatalf("unlinks = %v", in.unlinks)
	}
	if len(dl.deleted) != 1 || dl.deleted[0] != 10 || dl.rows[12] == nil || dl.rows[11] == nil {
		t.Fatalf("deleted = %v, want only the kept seed row of the withdrawn request", dl.deleted)
	}
	// "kept" was not active on its Drive copy: it is re-activated.
	if sd.dropSeed != 1 || !sd.pinned[hashOf(t)] || len(sd.ensured) != 1 {
		t.Fatalf("seeder = %+v", sd)
	}
}

// Two intents (two destinations) of one owner share ONE row: withdrawing one
// keeps the row and the torrent for the other.
func TestTickKeepsARowAnotherLinkUses(t *testing.T) {
	r, in, dl, sd := newFakes()
	src := "swarm/" + testHash + "/0"
	dl.rows[10] = &downloads.Download{ID: 10, KeepSeeding: true, InfoHash: testHash, FilePath: filepath.Join(driveCopy(t, 5), "movie.mkv"), FileSize: 5}
	sd.relocated[hashOf(t)] = true
	in.links = []Link{
		{IntentID: "stopped", OwnerID: 5, SourcePath: src, DownloadID: 10},
		{IntentID: "kept", OwnerID: 5, SourcePath: src, Requested: true, DownloadID: 10},
	}
	r.Tick(context.Background())
	if sd.dropSeed != 0 || !sd.pinned[hashOf(t)] || len(dl.deleted) != 0 || strings.Join(in.unlinks, ",") != "stopped" {
		t.Fatalf("dropSeed=%d pinned=%v deleted=%v unlinks=%v", sd.dropSeed, sd.pinned, dl.deleted, in.unlinks)
	}
}

// A removed row unpins its torrent unless another live link still seeds it.
func TestTickUnpinsARemovedSeed(t *testing.T) {
	r, in, _, sd := newFakes()
	sd.pinned[hashOf(t)] = true
	in.links = []Link{{IntentID: "removed", OwnerID: 5, SourcePath: "swarm/" + testHash + "/0", Requested: true, DownloadID: 99}}
	r.Tick(context.Background())
	if sd.pinned[hashOf(t)] || strings.Join(in.unlinks, ",") != "removed+clear" {
		t.Fatalf("pinned=%v unlinks=%v", sd.pinned, in.unlinks)
	}
}

// A healthy seed clears its error; a missing copy sets it.
func TestTickReportsSeedHealth(t *testing.T) {
	r, in, dl, sd := newFakes()
	root := driveCopy(t, 5)
	dl.rows[10] = &downloads.Download{ID: 10, KeepSeeding: true, InfoHash: testHash, FilePath: filepath.Join(root, "movie.mkv"), FileSize: 5}
	dl.rows[11] = &downloads.Download{ID: 11, KeepSeeding: true, InfoHash: testHash, FilePath: filepath.Join(root, "gone.mkv"), FileSize: 5}
	sd.relocated[hashOf(t)] = true
	src := "swarm/" + testHash + "/0"
	in.links = []Link{
		{IntentID: "healthy", OwnerID: 5, SourcePath: src, Requested: true, DownloadID: 10, SeedError: "old"},
		{IntentID: "gone", OwnerID: 5, SourcePath: src, Requested: true, DownloadID: 11},
	}
	r.Tick(context.Background())
	errs := in.errsSnapshot()
	if errs["healthy"] != "" || errs["gone"] != errMountUnavailable.Error() || len(sd.ensured) != 0 {
		t.Fatalf("errs=%v ensured=%v", errs, sd.ensured)
	}
	if _, wrote := errs["healthy"]; !wrote {
		t.Fatal("the healthy seed's old error was not cleared")
	}
}

// A kept row no intent references is dropped and removed.
func TestTickSweepsOrphanKeptRows(t *testing.T) {
	r, _, dl, sd := newFakes()
	dl.rows[20] = &downloads.Download{ID: 20, KeepSeeding: true, InfoHash: testHash}
	dl.rows[21] = &downloads.Download{ID: 21, InfoHash: testHash} // a normal download: never swept
	r.Tick(context.Background())
	if len(dl.deleted) != 1 || dl.deleted[0] != 20 || sd.dropSeed != 1 {
		t.Fatalf("deleted=%v dropSeed=%d", dl.deleted, sd.dropSeed)
	}
}
