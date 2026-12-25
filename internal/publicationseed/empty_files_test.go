package publicationseed

import (
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"testing/quick"

	"github.com/lgldsilva/jackui/internal/downloads"
)

// packWithEmpties is a pack whose files have the given sizes, published the way
// the batch does it: an empty file has no bytes to send, so it gets no
// intent and never reaches the Drive mount.
func packWithEmpties(t *testing.T, sizes []int64) (*Reconciler, *fakeIntents, *fakeDownloads, *fakeSeeder) {
	t.Helper()
	r, in, dl, sd := newFakes()
	in.stateful = true
	sd.files, sd.empty = len(sizes), map[int]bool{}
	onDrive := map[string]int{}
	for i, size := range sizes {
		if size == 0 {
			sd.empty[i] = true
			continue
		}
		onDrive["f"+strconv.Itoa(i)] = int(size)
	}
	root := packRoot(t, onDrive)
	for i, size := range sizes {
		if size > 0 {
			in.pending = append(in.pending, packCandidate(root, "pub-"+strconv.Itoa(i), "f"+strconv.Itoa(i), i, size))
		}
	}
	return r, in, dl, sd
}

// A file of zero bytes is never published, so it must not hold the pack back:
// two packs of thousands of files waited forever for theirs.
func TestTickSeedsAPackWhoseEmptyFilesAreNotOnDrive(t *testing.T) {
	for name, sizes := range map[string][]int64{
		"empty first":           {0, 0, 3, 4},
		"empty in the middle":   {3, 0, 4},
		"empty last":            {3, 4, 0},
		"one file with content": {0, 3, 0},
	} {
		t.Run(name, func(t *testing.T) {
			r, in, dl, sd := packWithEmpties(t, sizes)
			want := len(in.pending)
			tick(r)
			if len(in.links) != want || len(dl.created) != want || len(in.pending) != 0 {
				t.Fatalf("links=%d created=%d pending=%v errs=%v, want the %d files with content linked",
					len(in.links), len(dl.created), in.pending, in.errsSnapshot(), want)
			}
			if !sd.pinned[hashOf(t)] || len(sd.ensured) != 1 {
				t.Fatalf("pinned=%v ensured=%v, want one activation", sd.pinned, sd.ensured)
			}
			// The linked pack is judged whole too: it is not undone.
			assertStable(t, r, in, dl, sd)
		})
	}
}

// A file WITH content that is missing still holds the pack back, and still
// breaks a linked one.
func TestTickPackWithEmptiesStillWaitsForContent(t *testing.T) {
	r, in, dl, sd := packWithEmpties(t, []int64{0, 3, 0, 4})
	missing := in.pending[1]
	in.pending = in.pending[:1]
	tick(r)
	if len(dl.created) != 0 || in.errsSnapshot()["pub-1"] != errPackIncomplete.Error() {
		t.Fatalf("created=%v errs=%v, want the pack waiting for file 3", dl.created, in.errsSnapshot())
	}
	in.pending = append(in.pending, missing)
	tick(r)
	if len(in.links) != 2 {
		t.Fatalf("links = %v, want the pack linked once file 3 is verified", in.links)
	}
	ensured := len(sd.ensured)
	i := slices.IndexFunc(in.links, func(l Link) bool { return l.IntentID == "pub-3" })
	in.links[i].Requested = false
	delete(in.cands, "pub-3") // withdrawn: it does not wait again
	tick(r)
	if !slices.Contains(in.unlinks, "pub-1") || len(sd.ensured) != ensured || len(dl.rows) != 0 {
		t.Fatalf("unlinks=%v rows=%v, want the pack without file 3 undone", in.unlinks, dl.rows)
	}
}

// The Pending batch may cut a pack exactly at the number of files with
// content when an empty file has an intent of its own: the pack is judged by
// which files are there, not by how many.
func TestCompleteGroupJudgesFilesNotCount(t *testing.T) {
	r, in, _, _ := packWithEmpties(t, []int64{0, 3, 4})
	r.init()
	all := slices.Clone(in.pending)
	empty := packCandidate(all[0].SeedPath, "pub-0", "f0", 0, 0)
	if got := r.completeGroup(t.Context(), []Candidate{empty, all[0]}); in.torrentCalls != 1 || len(got) != 2 {
		t.Fatalf("calls=%d group=%v, want the pack re-read", in.torrentCalls, got)
	}
	if r.completeGroup(t.Context(), all); in.torrentCalls != 1 {
		t.Fatal("a group with every file of content must not be re-read")
	}
}

// An intent of an empty file (nothing creates one today) takes no part in the
// pack: it says so on itself, whether or not the file is on the mount.
func TestTickLeavesAnEmptyFilesIntentOut(t *testing.T) {
	r, in, dl, _ := packWithEmpties(t, []int64{0, 3, 4})
	in.pending = append(in.pending, packCandidate(in.pending[0].SeedPath, "pub-0", "f0", 0, 0))
	tick(r)
	if len(dl.created) != 2 || in.linkedTo("pub-0") != 0 || in.errsSnapshot()["pub-0"] != errEmptyFile.Error() {
		t.Fatalf("created=%d linked=%v errs=%v", len(dl.created), in.linked, in.errsSnapshot())
	}
	assertStable(t, r, in, dl, r.Seeder.(*fakeSeeder))
}

// While the pack waits for a file with content, the empty file's reason stays
// put: it is not rewritten with the pack's on every tick.
func TestTickEmptyFilesReasonIsStableWhileThePackWaits(t *testing.T) {
	r, in, _, _ := packWithEmpties(t, []int64{0, 3, 4})
	in.pending = []Candidate{packCandidate(in.pending[0].SeedPath, "pub-0", "f0", 0, 0), in.pending[0]}
	for range 3 {
		tick(r)
		errs := in.errsSnapshot()
		if errs["pub-0"] != errEmptyFile.Error() || errs["pub-1"] != errPackIncomplete.Error() {
			t.Fatalf("errs = %v", errs)
		}
	}
}

// A pack of nothing but empty files has nothing to seed.
func TestTickPackOfOnlyEmptyFilesSeedsNothing(t *testing.T) {
	r, in, dl, sd := packWithEmpties(t, []int64{0, 0})
	tick(r) // no intents at all: nothing happens
	root := t.TempDir()
	in.pending = []Candidate{packCandidate(root, "pub-0", "f0", 0, 0), packCandidate(root, "pub-1", "f1", 1, 0)}
	tick(r)
	errs := in.errsSnapshot()
	if len(dl.created) != 0 || len(sd.ensured) != 0 || errs["pub-0"] != errEmptyFile.Error() || errs["pub-1"] != errEmptyFile.Error() {
		t.Fatalf("created=%v ensured=%v errs=%v", dl.created, sd.ensured, errs)
	}
}

// Property: a pack is whole exactly when every file with content is a
// candidate, whatever empty files surround them.
func TestPackIsWholeIffEveryFileWithContentIsThere(t *testing.T) {
	holds := func(sizes, present []uint8) bool {
		shape := make(packShape, len(sizes))
		var group []Candidate
		whole := true
		for i, b := range sizes {
			shape[i] = int64(b % 3)
			switch {
			case shape[i] == 0:
			case i < len(present) && present[i]%4 == 0:
				whole = false
			default:
				group = append(group, packCandidate("/m", "pub", "f"+strconv.Itoa(i), i, shape[i]))
			}
		}
		return shape.whole(group) == whole && (validatePack(group, shape) == nil) == whole
	}
	if err := quick.Check(holds, nil); err != nil {
		t.Fatal(err)
	}
}

// A linked pack from before keeps its rows when its metainfo has empty files.
func TestTickKeepsALinkedPackWithEmptyFiles(t *testing.T) {
	r, in, dl, sd := linkedPack(t)
	sd.files, sd.empty = 4, map[int]bool{3: true}
	assertStable(t, r, in, dl, sd)
	if row := dl.rows[10]; row == nil || row.Status != downloads.StatusCompleted || filepath.Base(row.FilePath) != "a.mkv" {
		t.Fatalf("row = %+v", row)
	}
}
