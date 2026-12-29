package handlers

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transfer"
)

const (
	ourContent   = "movie-content"
	theirContent = "other-content" // same size: the case that deletes a source
)

// newFreshMove is a source file and a free destination, with no pending entry.
func newFreshMove(t *testing.T) pendingMove {
	t.Helper()
	m := newPendingMove(t)
	list, err := m.pending.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range list {
		if err := m.pending.Remove(context.Background(), p.ID); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, m.src, []byte(ourContent))
	return m
}

// untouched: the file that arrived at the destination is still theirs, and the
// source was neither moved nor deleted.
func (m pendingMove) untouched(t *testing.T) {
	t.Helper()
	if got, err := os.ReadFile(m.dst); err != nil || string(got) != theirContent {
		t.Errorf("destination = %q (%v), want the other file intact", got, err)
	}
	if got, err := os.ReadFile(m.src); err != nil || string(got) != ourContent {
		t.Errorf("source = %q (%v), want it intact", got, err)
	}
}

// queue submits the move behind a blocked queue and returns what frees it.
func (m pendingMove) queue(t *testing.T, mode string, allowed func() bool) (release func()) {
	t.Helper()
	info, err := os.Stat(m.src)
	if err != nil {
		t.Fatal(err)
	}
	d, err := m.store.Get(context.Background(), 0, 1) // the plan carries the row, as in promotePreparePlan
	if err != nil {
		t.Fatal(err)
	}
	tr := transfer.New(1)
	release = blockQueue(t, tr)
	o := &promoteOpts{store: m.store, pending: m.pending, concMode: mode,
		allowed: func(context.Context, int) (bool, error) { return allowed(), nil }}
	submitPromotePlans(o, tr, []*promotePlan{{d: d, src: m.src, dst: m.dst, srcInfo: info, files: 1, bytes: info.Size()}})
	return release
}

func (m pendingMove) resume(t *testing.T, allowed bool) {
	t.Helper()
	tr := transfer.New(1)
	ReconcilePendingTransfers(TransferResume{Pending: m.pending, Tracker: tr, Downloads: m.store, Streamer: streamer.NewForTesting(),
		Allowed: func(context.Context, int) (bool, error) { return allowed, nil }})
	blockQueue(t, tr)()
}

// The destination was free when the move was checked, not when it ran.
func Test_QueuedPromote_NeverClobbersAFileThatArrivedMeanwhile(t *testing.T) {
	for _, mode := range []string{"parallel", "serial"} {
		t.Run(mode, func(t *testing.T) {
			m := newFreshMove(t)
			release := m.queue(t, mode, func() bool { return true })
			writeFile(t, m.dst, []byte(theirContent))
			release()
			m.untouched(t)
			if m.kept(t) != 0 {
				t.Error("a move that cannot happen must not stay pending")
			}
		})
	}
}

// A refused move copied nothing, so its entry owns nothing at the destination.
func Test_RefusedPromote_DoesNotOwnItsDestination(t *testing.T) {
	m := newFreshMove(t)
	m.queue(t, "parallel", func() bool { return false })()
	if m.kept(t) != 1 {
		t.Fatal("the refused move must stay pending")
	}
	if hasPendingPromoteIntent(m.pending, m.src, m.dst) {
		t.Error("a move that never started may not turn an existing destination into its own")
	}
	writeFile(t, m.dst, []byte(theirContent))
	m.resume(t, true)
	m.untouched(t)
}

// The same for an entry whose copy was cut off before reaching the
// destination, when the resume is refused and something else lands there.
func Test_RefusedResume_DoesNotOwnAMissingDestination(t *testing.T) {
	m := newPendingMove(t) // as an earlier run left it
	writeFile(t, m.src, []byte(ourContent))
	m.resume(t, false)
	writeFile(t, m.dst, []byte(theirContent))
	m.resume(t, true)
	m.untouched(t)
}

// A copy that failed without creating the destination leaves it free too.
func Test_FailedPromote_DoesNotOwnAMissingDestination(t *testing.T) {
	m := newFreshMove(t)
	m.dst = filepath.Join(filepath.Dir(m.dst), "no-such-folder", "movie.mkv")
	m.queue(t, "parallel", func() bool { return true })()
	if m.kept(t) != 1 {
		t.Fatal("a failed copy stays pending")
	}
	if hasPendingPromoteIntent(m.pending, m.src, m.dst) {
		t.Error("the failed copy left nothing at the destination to own")
	}
}

// A move that never started moved nothing: whatever is at its destination is
// not this download's file.
func Test_RefusedPromote_NeverRepointsTheDownloadAtAnotherFile(t *testing.T) {
	m := newFreshMove(t)
	m.queue(t, "parallel", func() bool { return false })()
	if err := os.Remove(m.src); err != nil {
		t.Fatal(err)
	}
	writeFile(t, m.dst, []byte(theirContent))
	m.resume(t, true)
	rows, err := m.store.List(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range rows {
		if d.FilePath == m.dst {
			t.Error("the download row was pointed at a file it never moved")
		}
	}
}
