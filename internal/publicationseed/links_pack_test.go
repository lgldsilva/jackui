package publicationseed

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/downloads"
)

var packFiles = []struct {
	name string
	size int64
}{{"a.mkv", 3}, {"b.mkv", 4}, {"c.srt", 2}}

// linkedPack sets up a 3-file pack of owner 5 linked through rows 10..12
// (file i on row 10+i, intent pub-i), active on its Drive folder. The intent
// fakes are stateful: unlink sends an intent back to pending, link takes it.
func linkedPack(t *testing.T) (*Reconciler, *fakeIntents, *fakeDownloads, *fakeSeeder) {
	t.Helper()
	r, in, dl, sd := newFakes()
	sd.files = 3
	in.stateful = true
	root := packRoot(t, map[string]int{"a.mkv": 3, "b.mkv": 4, "c.srt": 2})
	for i, f := range packFiles {
		id := 10 + i
		dl.rows[id] = &downloads.Download{ID: id, UserID: 5, KeepSeeding: true, Status: downloads.StatusCompleted,
			InfoHash: testHash, FileIndex: i, FilePath: filepath.Join(root, f.name), FileSize: f.size}
		intent := "pub-" + strconv.Itoa(i)
		in.cands[intent] = packCandidate(root, intent, f.name, i, f.size)
		in.links = append(in.links, Link{IntentID: intent, OwnerID: 5,
			SourcePath: "swarm/" + testHash + "/" + strconv.Itoa(i), Requested: true, DownloadID: int64(id)})
	}
	dl.nextID = 100
	sd.pinned[hashOf(t)] = true
	sd.relocated[hashOf(t)] = true
	return r, in, dl, sd
}

func tick(r *Reconciler) {
	r.Tick(context.Background())
	r.wg.Wait()
}

// assertPackBroken: the surviving files' links are undone (rows removed,
// requests KEPT: they wait as pending for the pack to be whole again) and
// the torrent is no longer pinned to the partial Drive copy.
func assertPackBroken(t *testing.T, in *fakeIntents, dl *fakeDownloads, sd *fakeSeeder, survivors []string, rows []int) {
	t.Helper()
	for _, id := range survivors {
		if !slices.Contains(in.unlinks, id) {
			t.Fatalf("unlinks = %v, want %s unlinked", in.unlinks, id)
		}
		if _, forgot := in.forgets[id]; forgot {
			t.Fatalf("forgets = %v, %s's request must be kept", in.forgets, id)
		}
		if got := in.errsSnapshot()[id]; got != errPackIncomplete.Error() {
			t.Fatalf("seed_error[%s] = %q, want the incomplete-pack reason", id, got)
		}
	}
	for _, id := range rows {
		if dl.rows[id] != nil {
			t.Fatalf("row %d kept, want the partial pack's rows removed (deleted %v)", id, dl.deleted)
		}
	}
	if sd.pinned[hashOf(t)] {
		t.Fatalf("pinned=%v, want the partial pack unpinned", sd.pinned)
	}
	if len(sd.ensured) != 0 {
		t.Fatalf("ensured = %v, want no re-activation of a partial pack", sd.ensured)
	}
}

// assertStopped: once the last row of the partial pack is removed nothing
// else needs the torrent, so it is stopped, not just unpinned.
func assertStopped(t *testing.T, sd *fakeSeeder) {
	t.Helper()
	if sd.dropSeed == 0 {
		t.Fatal("partial pack not stopped")
	}
}

// assertStable: a tick that changes nothing.
func assertStable(t *testing.T, r *Reconciler, in *fakeIntents, dl *fakeDownloads, sd *fakeSeeder) {
	t.Helper()
	created, deleted, unlinks, ensured := len(dl.created), len(dl.deleted), len(in.unlinks), len(sd.ensured)
	tick(r)
	if len(dl.created) != created || len(dl.deleted) != deleted || len(in.unlinks) != unlinks || len(sd.ensured) != ensured {
		t.Fatalf("tick not stable: created %d→%d deleted %d→%d unlinks %d→%d ensured %d→%d",
			created, len(dl.created), deleted, len(dl.deleted), unlinks, len(in.unlinks), ensured, len(sd.ensured))
	}
}

// #356 regression: a linked pack whose file row the user removed stops
// seeding as a whole — the siblings alone are a partial pack. The removal is
// confirmed by forget first (a transient miss must not break the pack), the
// pack breaks on the next tick, waits without churn, and re-links as one once
// the file is requested again.
func TestTickBreaksAPackWhoseFileRowWasRemovedAndReLinksIt(t *testing.T) {
	r, in, dl, sd := linkedPack(t)
	delete(dl.rows, 11)
	tick(r)
	if in.forgets["pub-1"] != errSeedRemoved.Error() || len(in.unlinks) != 0 {
		t.Fatalf("forgets=%v unlinks=%v, want the removal confirmed first", in.forgets, in.unlinks)
	}
	tick(r)
	assertPackBroken(t, in, dl, sd, []string{"pub-0", "pub-2"}, []int{10, 12})
	assertStopped(t, sd)
	assertStable(t, r, in, dl, sd) // pending, incomplete: no rows created

	in.pending = append(in.pending, in.cands["pub-1"]) // requested again
	tick(r)
	if len(in.pending) != 0 || len(in.links) != 3 || len(sd.ensured) != 1 || !sd.pinned[hashOf(t)] {
		t.Fatalf("pending=%v links=%v ensured=%v, want the whole pack re-linked with one activation", in.pending, in.links, sd.ensured)
	}
	assertStable(t, r, in, dl, sd)
}

// One read that misses a row never tears down a whole pack.
func TestTickTransientRowMissKeepsTheWholePack(t *testing.T) {
	r, in, dl, sd := linkedPack(t)
	dl.vanished[11] = 1
	tick(r)
	if len(in.unlinks) != 0 || len(dl.deleted) != 0 || sd.dropSeed != 0 || len(in.forgets) != 0 {
		t.Fatalf("unlinks=%v deleted=%v dropSeed=%d forgets=%v", in.unlinks, dl.deleted, sd.dropSeed, in.forgets)
	}
}

// A stopped file row (stop-seed from Downloads) breaks the pack in the same
// tick. The pack's own rows (the stopped one included) never count as
// "another download needs it", so the torrent is stopped.
func TestTickBreaksAPackWhoseFileWasStopped(t *testing.T) {
	r, in, dl, sd := linkedPack(t)
	now := time.Now()
	dl.rows[12].SeedStoppedAt = &now
	tick(r)
	if in.forgets["pub-2"] != errSeedStopped.Error() {
		t.Fatalf("forgets = %v", in.forgets)
	}
	assertPackBroken(t, in, dl, sd, []string{"pub-0", "pub-1"}, []int{10, 11})
	assertStopped(t, sd)
}

// Withdrawing one file's seed request undoes the whole pack's links.
func TestTickBreaksAPackWhenOneRequestIsWithdrawn(t *testing.T) {
	r, in, dl, sd := linkedPack(t)
	in.links[0].Requested = false
	delete(in.cands, "pub-0") // a withdrawn request is not pending
	tick(r)
	if dl.rows[10] != nil {
		t.Fatalf("withdrawn file's row kept")
	}
	assertPackBroken(t, in, dl, sd, []string{"pub-1", "pub-2"}, []int{11, 12})
	assertStopped(t, sd)
	assertStable(t, r, in, dl, sd)
}

// Archiving one file parks the WHOLE pack — stopped once, every row, link
// and request kept — and unarchiving it re-activates the pack.
func TestTickParksAPackWithAnArchivedFile(t *testing.T) {
	r, in, dl, sd := linkedPack(t)
	now := time.Now()
	in.links[1].Archived = true
	dl.rows[11].ArchivedAt = &now // archiving a publication archives its seed row
	tick(r)
	tick(r)
	if len(in.unlinks) != 0 || len(dl.deleted) != 0 || len(in.forgets) != 0 {
		t.Fatalf("unlinks=%v deleted=%v forgets=%v, want the pack parked, nothing undone", in.unlinks, dl.deleted, in.forgets)
	}
	if sd.dropSeed != 1 || sd.pinned[hashOf(t)] || len(sd.ensured) != 0 {
		t.Fatalf("dropSeed=%d pinned=%v ensured=%v, want one stop", sd.dropSeed, sd.pinned, sd.ensured)
	}

	in.links[1].Archived = false
	dl.rows[11].ArchivedAt = nil
	sd.relocated[hashOf(t)] = false
	tick(r)
	if !sd.pinned[hashOf(t)] || len(sd.ensured) != 1 || len(dl.deleted) != 0 {
		t.Fatalf("pinned=%v ensured=%v deleted=%v, want the unarchived pack re-activated", sd.pinned, sd.ensured, dl.deleted)
	}
}

// A whole pack is left alone; a link of a torrent whose metadata this node
// does not hold is never judged (no file count to check against).
func TestTickKeepsWholePacksAndUnknownTorrents(t *testing.T) {
	r, in, dl, sd := linkedPack(t)
	assertStable(t, r, in, dl, sd)
	if sd.dropSeed != 0 || len(in.errsSnapshot()) != 0 {
		t.Fatalf("whole pack touched: dropSeed=%d errs=%v", sd.dropSeed, in.errsSnapshot())
	}

	r, in, dl, sd = linkedPack(t)
	sd.files = 0 // metadata unknown
	in.links = in.links[:2]
	tick(r)
	if len(in.unlinks) != 0 || len(dl.deleted) != 0 || sd.dropSeed != 0 {
		t.Fatalf("unknown torrent judged: unlinks=%v deleted=%v dropSeed=%d", in.unlinks, dl.deleted, sd.dropSeed)
	}
}

// Packs are judged per owner: another owner's whole pack of the same torrent
// keeps it seeding while this owner's partial links are undone.
func TestTickBrokenPackSparesAnotherOwnersWholePack(t *testing.T) {
	r, in, dl, sd := linkedPack(t)
	for i := 0; i < 2; i++ { // owner 7 has files 0 and 1 only
		id := 20 + i
		dl.rows[id] = &downloads.Download{ID: id, UserID: 7, KeepSeeding: true, InfoHash: testHash, FileIndex: i,
			FilePath: dl.rows[10+i].FilePath, FileSize: dl.rows[10+i].FileSize}
		in.links = append(in.links, Link{IntentID: "other-" + strconv.Itoa(i), OwnerID: 7,
			SourcePath: "swarm/" + testHash + "/" + strconv.Itoa(i), Requested: true, DownloadID: int64(id)})
	}
	tick(r)
	if !slices.Equal(in.unlinks, []string{"other-0", "other-1"}) || dl.rows[20] != nil || dl.rows[21] != nil {
		t.Fatalf("unlinks=%v deleted=%v, want only owner 7's partial links undone", in.unlinks, dl.deleted)
	}
	if sd.dropSeed != 0 || !sd.pinned[hashOf(t)] {
		t.Fatalf("dropSeed=%d pinned=%v, want owner 5's whole pack still seeding", sd.dropSeed, sd.pinned)
	}
}

// Two destinations of one owner share a file's row: a broken pack removes
// each shared row once.
func TestTickBrokenPackRemovesASharedRowOnce(t *testing.T) {
	r, in, dl, sd := linkedPack(t)
	in.links = append(in.links, Link{IntentID: "dest2-0", OwnerID: 5, SourcePath: "swarm/" + testHash + "/0", Requested: true, DownloadID: 10})
	now := time.Now()
	dl.rows[12].SeedStoppedAt = &now
	tick(r)
	if n := slices.Index(dl.deleted, 10); n < 0 || slices.Index(dl.deleted[n+1:], 10) >= 0 {
		t.Fatalf("deleted = %v, want row 10 removed exactly once", dl.deleted)
	}
	if !slices.Contains(in.unlinks, "dest2-0") || !slices.Contains(in.unlinks, "pub-0") || sd.pinned[hashOf(t)] {
		t.Fatalf("unlinks=%v pinned=%v", in.unlinks, sd.pinned)
	}
}

// The link is cleared before its row is removed: an unlink that fails keeps
// the row (the link never points at a removed row, which would forget the
// request); a row that survives its removal is left to the orphan sweep.
func TestTickBreakPackUnlinksBeforeRemovingTheRow(t *testing.T) {
	r, in, dl, _ := linkedPack(t)
	now := time.Now()
	dl.rows[12].SeedStoppedAt = &now
	in.unlinkErr = errors.New("db down")
	tick(r)
	if dl.rows[10] == nil || dl.rows[11] == nil || len(in.unlinks) != 0 {
		t.Fatalf("rows=%v unlinks=%v, want rows kept while their links stand", dl.rows, in.unlinks)
	}

	in.unlinkErr = nil
	dl.deleteErr = errors.New("db down")
	tick(r)
	if !slices.Contains(in.unlinks, "pub-0") || !slices.Contains(in.unlinks, "pub-1") || len(in.forgets) != 1 {
		t.Fatalf("unlinks=%v forgets=%v, want links undone, requests kept", in.unlinks, in.forgets)
	}
}

// #356 review: a pack one of whose files already has a row the seed cannot
// link to (the owner's own download) is refused BEFORE any row is created —
// never linked partially, undone and re-created every tick.
func TestTickPackWithAnUnusableRowNeverChurns(t *testing.T) {
	r, in, dl, sd := newFakes()
	sd.files = 3
	root := packRoot(t, map[string]int{"a.mkv": 3, "b.mkv": 4, "c.srt": 2})
	for i, f := range packFiles {
		in.pending = append(in.pending, packCandidate(root, "pub-"+strconv.Itoa(i), f.name, i, f.size))
	}
	dl.rows[50] = &downloads.Download{ID: 50, UserID: 5, InfoHash: testHash, FileIndex: 1, Status: downloads.StatusCompleted}
	for range 3 {
		tick(r)
	}
	if len(dl.created) != 0 || len(dl.deleted) != 0 || len(in.linked) != 0 {
		t.Fatalf("created=%v deleted=%v linked=%v, want nothing touched", dl.created, dl.deleted, in.linked)
	}
	for _, id := range []string{"pub-0", "pub-1", "pub-2"} {
		if got := in.errsSnapshot()[id]; got != errOwnDownload.Error() {
			t.Fatalf("seed_error[%s] = %q", id, got)
		}
	}

	delete(dl.rows, 50)
	dl.byKeyErr = errors.New("db down")
	tick(r)
	if len(dl.created) != 0 || in.errsSnapshot()["pub-0"] != errRecordSeed.Error() {
		t.Fatalf("created=%v errs=%v, want a lookup failure to create nothing", dl.created, in.errsSnapshot())
	}
}

// The activation started by one file of a pack may finish just after another
// file saw the torrent inactive: it must not be dropped and opened again.
func TestTickDoesNotReopenAPackJustActivated(t *testing.T) {
	r, in, _, sd := linkedPack(t)
	h := hashOf(t)
	sd.relocated[h] = false
	sd.afterRelocated = func() { sd.mu.Lock(); sd.relocated[h] = true; sd.mu.Unlock() }
	tick(r)
	if _, drops, ensured := sd.counts(); drops != 0 || ensured != 0 {
		t.Fatalf("drops=%d ensured=%d, want the running seed left alone", drops, ensured)
	}
	if errs := in.errsSnapshot(); errs["pub-0"] != "" {
		t.Fatalf("errs = %v", errs)
	}
	if len(r.activating) != 0 {
		t.Fatalf("activation claim leaked: %v", r.activating)
	}
}
