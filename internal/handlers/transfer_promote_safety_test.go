package handlers

import (
	"os"
	"testing"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// Canceling a promotion that is still waiting in the queue stops it: nothing
// moves, and the next start does not bring it back.
func Test_PromoteCanceledInTheQueueNeverRuns(t *testing.T) {
	for _, mode := range []string{"parallel", "serial"} {
		t.Run(mode, func(t *testing.T) {
			m := newPendingMove(t)
			if _, err := m.pending.List(t.Context()); err != nil {
				t.Fatal(err)
			}
			clearPending(t, m)
			if err := os.WriteFile(m.src, []byte("movie-content"), 0o600); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(m.src)
			if err != nil {
				t.Fatal(err)
			}
			tr := transfer.New(1)
			release := blockQueue(t, tr)
			o := &promoteOpts{store: m.store, pending: m.pending, concMode: mode}
			submitPromotePlans(o, tr, []*promotePlan{{d: &downloads.Download{ID: 1, Name: "movie.mkv"}, src: m.src, dst: m.dst, srcInfo: info, files: 1, bytes: info.Size()}})
			for _, job := range tr.List(0, true) {
				if job.Kind == "promote" {
					tr.Cancel(job.ID, 0, true)
				}
			}
			release()
			if _, err := os.Stat(m.src); err != nil {
				t.Errorf("the source must stay where it is: %v", err)
			}
			if _, err := os.Stat(m.dst); !os.IsNotExist(err) {
				t.Error("a canceled promotion ran")
			}
			if m.kept(t) != 0 {
				t.Error("a canceled promotion was left to run at the next start")
			}
		})
	}
}

func clearPending(t *testing.T, m pendingMove) {
	t.Helper()
	list, err := m.pending.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range list {
		if err := m.pending.Remove(t.Context(), p.ID); err != nil {
			t.Fatal(err)
		}
	}
}

// Source and destination both absent is what a drive that did not mount looks
// like: the entry waits, unless the download itself is gone.
func Test_ReconcilePromote_KeepsAnEntryWhoseDiskIsAway(t *testing.T) {
	run := func(m pendingMove) {
		ReconcilePendingTransfers(TransferResume{Pending: m.pending, Tracker: transfer.New(), Downloads: m.store, Streamer: streamer.NewForTesting()})
	}
	m := newPendingMove(t)
	run(m)
	if m.kept(t) != 1 {
		t.Fatal("the entry was dropped with neither side readable")
	}
	list, err := m.pending.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	pl := decodePromote(list[0])
	if _, err := m.store.DeleteScoped(t.Context(), pl.UserID, pl.DownloadID, true); err != nil {
		t.Fatal(err)
	}
	run(m)
	if m.kept(t) != 0 {
		t.Fatal("an entry of a removed download must be dropped")
	}
}

// A resumed move may be split between both sides: canceling it while it waits
// keeps the entry, or nothing would ever finish the move.
func Test_PromoteCanceledResumeWithACopyStartedKeepsItsEntry(t *testing.T) {
	m := newPendingMove(t)
	clearPending(t, m)
	for _, path := range []string{m.src, m.dst} {
		if err := os.WriteFile(path, []byte("movie-content"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(m.src)
	if err != nil {
		t.Fatal(err)
	}
	tr := transfer.New(1)
	release := blockQueue(t, tr)
	o := &promoteOpts{store: m.store, pending: m.pending}
	submitPromotePlans(o, tr, []*promotePlan{{d: &downloads.Download{ID: 1, Name: "movie.mkv"}, src: m.src, dst: m.dst, srcInfo: info, files: 1, bytes: info.Size(), resume: true}})
	for _, job := range tr.List(0, true) {
		if job.Kind == "promote" {
			tr.Cancel(job.ID, 0, true)
		}
	}
	release()
	if m.kept(t) != 1 {
		t.Fatal("the entry of a half-done move was dropped")
	}
	// And the next start finishes it.
	m.resume(t, true)
	d, err := m.store.Get(t.Context(), 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if text(t, m.src) != "" || text(t, m.dst) != "movie-content" || d.FilePath != m.dst || m.kept(t) != 0 {
		t.Errorf("source %q, destination %q, download at %q, entries %d", text(t, m.src), text(t, m.dst), d.FilePath, m.kept(t))
	}
}
