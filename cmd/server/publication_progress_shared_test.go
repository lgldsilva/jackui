package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/publicationprogress"
)

type fakeShare struct {
	mu       sync.Mutex
	written  map[string][]publicationprogress.Snapshot
	fresh    map[string]publicationprogress.Snapshot
	freshErr error
	reads    int
}

func (f *fakeShare) Replace(_ context.Context, node string, snaps []publicationprogress.Snapshot) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.written == nil {
		f.written = map[string][]publicationprogress.Snapshot{}
	}
	f.written[node] = snaps
	return nil
}

func (f *fakeShare) Fresh(context.Context) (map[string]publicationprogress.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return f.fresh, f.freshErr
}

// The progress of an upload another node runs is reported here from what
// that node shared; this node's own counters (and speed) win for its own.
func TestSharedProgressReportsOtherNodes(t *testing.T) {
	share := &fakeShare{fresh: map[string]publicationprogress.Snapshot{
		"remote": {IntentID: "remote", NodeID: "arm", Bytes: 700, RateBps: 70},
		"mine":   {IntentID: "mine", NodeID: "home", Bytes: 1},
	}}
	local := newPublicationProgress()
	p := newSharedProgress(local, share, "home")
	now := time.Unix(1000, 0)
	p.now = func() time.Time { return now }

	if n, ok := p.BytesRead("remote"); !ok || n != 700 {
		t.Fatalf("remote bytes = %d %v", n, ok)
	}
	if r, ok := p.RateBps("remote"); !ok || r != 70 {
		t.Fatalf("remote rate = %d %v", r, ok)
	}
	if _, ok := p.BytesRead("mine"); ok {
		t.Fatal("this node's own stale row is not news")
	}
	if _, ok := p.BytesRead("absent"); ok {
		t.Fatal("unknown intent must report nothing")
	}
	if share.reads != 1 {
		t.Fatalf("reads within the window must reuse the last answer: %d", share.reads)
	}

	n := local.track("mine", nil)
	cb := n.(*countedBody)
	cb.n.Add(100)
	snaps := p.snapshots()
	if len(snaps) != 1 || snaps[0].Bytes != 100 || snaps[0].NodeID != "home" {
		t.Fatalf("snapshots = %+v", snaps)
	}
	now = now.Add(2 * time.Second)
	cb.n.Add(300)
	snaps = p.snapshots()
	if snaps[0].RateBps != 150 {
		t.Fatalf("rate = %d, want 150", snaps[0].RateBps)
	}
	if b, ok := p.BytesRead("mine"); !ok || b != 400 {
		t.Fatalf("local bytes = %d %v", b, ok)
	}
	if r, ok := p.RateBps("mine"); !ok || r != 150 {
		t.Fatalf("local rate = %d %v", r, ok)
	}
	cb.once.Do(cb.done)
	if snaps = p.snapshots(); len(snaps) != 0 {
		t.Fatalf("a finished upload must drop out: %+v", snaps)
	}
	if _, ok := p.rates["mine"]; ok {
		t.Fatal("a finished upload's speed must be forgotten")
	}
}

func TestSharedProgressReadFailureKeepsLastAnswer(t *testing.T) {
	share := &fakeShare{fresh: map[string]publicationprogress.Snapshot{"r": {IntentID: "r", NodeID: "arm", Bytes: 5}}}
	p := newSharedProgress(newPublicationProgress(), share, "home")
	now := time.Unix(1000, 0)
	p.now = func() time.Time { return now }
	if _, ok := p.BytesRead("r"); !ok {
		t.Fatal("first read")
	}
	share.freshErr = errors.New("db down")
	now = now.Add(progressReadEvery)
	if n, ok := p.BytesRead("r"); !ok || n != 5 {
		t.Fatal("a failed read keeps the last answer")
	}
	now = now.Add(publicationprogress.StaleAfter + progressReadEvery)
	if _, ok := p.BytesRead("r"); ok {
		t.Fatal("past StaleAfter without a good read nothing is reported")
	}
}

func TestSharedProgressRunFlushesAndClears(t *testing.T) {
	share := &fakeShare{}
	local := newPublicationProgress()
	local.track("x", nil).(*countedBody).n.Add(9)
	p := newSharedProgress(local, share, "home")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.run(ctx, 10*time.Millisecond); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		share.mu.Lock()
		got := share.written["home"]
		share.mu.Unlock()
		if len(got) == 1 && got[0].Bytes == 9 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("run never flushed")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	share.mu.Lock()
	defer share.mu.Unlock()
	if len(share.written["home"]) != 0 {
		t.Fatal("stopping must clear the node's rows")
	}
}

func TestUserProgressFallsBackToLocal(t *testing.T) {
	a := &publicationApp{progress: newPublicationProgress()}
	if a.userProgress() != a.progress {
		t.Fatal("without a shared store the local counters answer")
	}
	a.shared = newSharedProgress(a.progress, &fakeShare{}, "home")
	if a.userProgress() != a.shared {
		t.Fatal("with a shared store it answers")
	}
}
