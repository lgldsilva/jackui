package publicationseed

import (
	"context"
	"strconv"
	"testing"
)

func TestNextCursor(t *testing.T) {
	full := make([]Candidate, maxBatch)
	if got := nextCursor(full[:3], "x"); got != "" {
		t.Fatalf("short batch = %q, want a restart", got)
	}
	full[maxBatch-1] = Candidate{IntentID: "last", SeedError: "waiting"}
	if got := nextCursor(full, "x"); got != "last" {
		t.Fatalf("full batch ending refused = %q", got)
	}
	full[maxBatch-1] = Candidate{IntentID: "healthy"}
	if got := nextCursor(full, "x"); got != "x" {
		t.Fatalf("full batch of healthy candidates = %q, want the cursor kept", got)
	}
}

// The tick hands Pending the cursor the previous full batch ended on.
func TestTickRotatesThroughRefusedCandidates(t *testing.T) {
	r, in, _, _ := newFakes()
	for i := 0; i < maxBatch; i++ {
		in.pending = append(in.pending, Candidate{IntentID: "w-" + strconv.Itoa(i), OwnerID: 5, SourcePath: "swarm/bogus/0", SeedError: "waiting"})
	}
	tick(r)
	tick(r)
	if len(in.afters) != 2 || in.afters[0] != "" || in.afters[1] != "w-"+strconv.Itoa(maxBatch-1) {
		t.Fatalf("cursors = %v", in.afters)
	}
}

// completeGroup leaves a whole group alone and never shrinks a group when
// the re-read finds fewer candidates (a concurrent link).
func TestCompleteGroupGuards(t *testing.T) {
	r, in, _, sd := newFakes()
	sd.files = 2
	r.init()
	src := func(i int) string { return "swarm/" + testHash + "/" + strconv.Itoa(i) }
	whole := []Candidate{{IntentID: "a", OwnerID: 5, SourcePath: src(0)}, {IntentID: "b", OwnerID: 5, SourcePath: src(1)}}
	if got := r.completeGroup(context.Background(), whole); len(got) != 2 || in.torrentCalls != 0 {
		t.Fatalf("whole group = %v, calls %d", got, in.torrentCalls)
	}
	short := []Candidate{{IntentID: "a", OwnerID: 5, SourcePath: src(0), SeedPath: "/gone"}}
	if got := r.completeGroup(context.Background(), short); len(got) != 1 || got[0].IntentID != "a" || in.torrentCalls != 1 {
		t.Fatalf("short re-read = %v, calls %d", got, in.torrentCalls)
	}
}
