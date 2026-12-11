package publicationseed

import (
	"errors"
	"strconv"
	"strings"
	"testing"
)

// fullBatch fills Pending to maxBatch: files 0 and 1 of a 3-file pack plus
// filler singletons; file 2 of the pack lies past the batch.
func fullBatch(t *testing.T) (*Reconciler, *fakeIntents, *fakeDownloads) {
	t.Helper()
	r, in, dl, sd := newFakes()
	sd.files = 3
	root := packRoot(t, map[string]int{"a.mkv": 3, "b.mkv": 4, "c.srt": 2})
	in.pending = append(in.pending, packCandidate(root, "pub-0", "a.mkv", 0, 3), packCandidate(root, "pub-1", "b.mkv", 1, 4))
	for i := len(in.pending); i < maxBatch; i++ {
		in.pending = append(in.pending, Candidate{IntentID: "filler-" + strconv.Itoa(i), OwnerID: 5, SourcePath: "swarm/bogus/0", SeedPath: root})
	}
	other := packCandidate(root, "pub-2-other-mount", "c.srt", 2, 2)
	other.SeedPath = t.TempDir()
	in.beyond = []Candidate{packCandidate(root, "pub-2", "c.srt", 2, 2), other}
	return r, in, dl
}

// #356: a pack the Pending batch cut short is re-read whole (same owner, same
// mount) and seeds; without the re-read it would wait forever.
func TestTickCompletesAPackCutByTheBatch(t *testing.T) {
	r, in, dl := fullBatch(t)
	tick(r)
	if in.torrentCalls != 1 || len(dl.created) != 3 || in.linkedTo("pub-2") == 0 || in.linkedTo("pub-2-other-mount") != 0 {
		t.Fatalf("calls=%d created=%d linked=%v, want the pack completed on its own mount", in.torrentCalls, len(dl.created), in.linked)
	}
}

// A failed re-read keeps the short group: it waits, nothing is created.
func TestTickCompleteGroupFailureWaits(t *testing.T) {
	r, in, dl := fullBatch(t)
	in.torrentErr = errors.New("db down")
	tick(r)
	if len(dl.created) != 0 || in.errsSnapshot()["pub-0"] != errPackIncomplete.Error() {
		t.Fatalf("created=%d errs=%v", len(dl.created), in.errsSnapshot()["pub-0"])
	}
}

// A batch that is not full never re-reads.
func TestTickShortBatchNeverReReads(t *testing.T) {
	r, in, _ := fullBatch(t)
	in.pending = in.pending[:2]
	tick(r)
	if in.torrentCalls != 0 || in.errsSnapshot()["pub-0"] != errPackIncomplete.Error() {
		t.Fatalf("calls=%d errs=%v", in.torrentCalls, in.errsSnapshot())
	}
}

func TestSortByFileIndexIsStable(t *testing.T) {
	src := func(i int) string { return "swarm/" + strings.Repeat("ab", 20) + "/" + strconv.Itoa(i) }
	items := []Candidate{{IntentID: "c", SourcePath: src(2)}, {IntentID: "x", SourcePath: "garbage"},
		{IntentID: "a1", SourcePath: src(1)}, {IntentID: "a2", SourcePath: src(1)}}
	sortByFileIndex(items)
	var got []string
	for _, c := range items {
		got = append(got, c.IntentID)
	}
	if strings.Join(got, ",") != "x,a1,a2,c" {
		t.Fatalf("order = %v", got)
	}
}
