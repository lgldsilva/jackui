package publicationseed

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/downloads"
)

// #356 review: two owners' parked packs of one torrent (one archived row
// each) still stop it — the rows no link keeps seeding never count as
// "another download needs it", whoever owns them.
func TestTickTwoOwnersParkedPacksStopTheTorrent(t *testing.T) {
	r, in, dl, sd := linkedPack(t)
	now := time.Now()
	in.links[1].Archived = true
	dl.rows[11].ArchivedAt = &now
	for i := range packFiles { // owner 7: the same pack, file 0 archived
		id := 20 + i
		dl.rows[id] = &downloads.Download{ID: id, UserID: 7, KeepSeeding: true, Status: downloads.StatusCompleted,
			InfoHash: testHash, FileIndex: i, FilePath: dl.rows[10+i].FilePath, FileSize: dl.rows[10+i].FileSize}
		in.links = append(in.links, Link{IntentID: "other-" + strconv.Itoa(i), OwnerID: 7, Archived: i == 0,
			SourcePath: "swarm/" + testHash + "/" + strconv.Itoa(i), Requested: true, DownloadID: int64(id)})
	}
	dl.rows[20].ArchivedAt = &now
	tick(r)
	if sd.dropSeed == 0 || sd.pinned[hashOf(t)] || len(dl.deleted) != 0 {
		t.Fatalf("dropSeed=%d pinned=%v deleted=%v, want the torrent stopped, nothing removed", sd.dropSeed, sd.pinned, dl.deleted)
	}
}

// #356 review: a pack whose file already has an ARCHIVED row (the same pack
// parked on another destination) is refused before linking, so it never
// re-activates a parked seed; and any activation forgets the park, so the
// torrent can be parked again.
func TestPackRefusesAnArchivedRowAndActivationUnparks(t *testing.T) {
	r, in, dl, sd := newFakes()
	sd.files = 3
	root := packRoot(t, map[string]int{"a.mkv": 3, "b.mkv": 4, "c.srt": 2})
	for i, f := range packFiles {
		in.pending = append(in.pending, packCandidate(root, "d2-"+strconv.Itoa(i), f.name, i, f.size))
	}
	now := time.Now()
	dl.rows[40] = &downloads.Download{ID: 40, UserID: 5, KeepSeeding: true, Status: downloads.StatusCompleted,
		InfoHash: testHash, FileIndex: 0, ArchivedAt: &now}
	tick(r)
	if len(dl.created) != 0 || len(sd.ensured) != 0 || in.errsSnapshot()["d2-0"] != errArchived.Error() {
		t.Fatalf("created=%v ensured=%v errs=%v", dl.created, sd.ensured, in.errsSnapshot())
	}

	r.parked[hashOf(t)] = true
	r.activate(context.Background(), "x", "", hashOf(t), &downloads.Download{ID: 1, InfoHash: testHash})
	r.wg.Wait()
	if r.parked[hashOf(t)] {
		t.Fatal("activation kept the torrent marked parked")
	}
}

// A linked torrent whose metainfo this node lost is fetched in the
// background, so its pack gets judged once it is back.
func TestTickResolvesUnknownLinkedMetadata(t *testing.T) {
	r, in, _, sd := linkedPack(t)
	sd.files = 0
	in.links = in.links[:2]
	tick(r)
	if resolves, _, _ := sd.counts(); resolves == 0 {
		t.Fatal("unknown linked torrent not resolved")
	}
}

// #356 review: a pack linked whole on one destination never hides a partial
// link of the same pack on another — the partial one is undone (its shared
// rows kept for the whole one, the torrent kept seeding) and re-links whole.
func TestTickPartialSecondDestinationIsUndone(t *testing.T) {
	r, in, dl, sd := linkedPack(t)
	for i := 0; i < 2; i++ { // D2 linked files 0 and 1 only, on the shared rows
		in.links = append(in.links, Link{IntentID: "d2-" + strconv.Itoa(i), OwnerID: 5, Destination: "acct/d2",
			SourcePath: "swarm/" + testHash + "/" + strconv.Itoa(i), Requested: true, DownloadID: int64(10 + i)})
	}
	tick(r)
	if len(in.unlinks) != 2 || in.unlinks[0] != "d2-0" || in.unlinks[1] != "d2-1" {
		t.Fatalf("unlinks = %v, want only D2's partial links undone", in.unlinks)
	}
	if len(dl.deleted) != 0 || sd.dropSeed != 0 || !sd.pinned[hashOf(t)] {
		t.Fatalf("deleted=%v dropSeed=%d pinned=%v, want D1's whole pack untouched", dl.deleted, sd.dropSeed, sd.pinned)
	}
}
