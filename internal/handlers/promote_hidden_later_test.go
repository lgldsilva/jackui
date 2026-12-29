package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// What was hidden while a promotion waited in the queue, a restart included,
// stays where it is, unless the request had hidden items revealed.
func TestPromote_HiddenWhileQueuedStays(t *testing.T) {
	below := func(src string) hiddenDownloadFilter {
		return hiddenDownloadFilter{prefixes: []string{filepath.Join(src, "Extras")}}
	}
	itself := func(src string) hiddenDownloadFilter { return hiddenDownloadFilter{prefixes: []string{src}} }
	cases := map[string]struct {
		hide     func(src string) hiddenDownloadFilter
		err      error
		revealed bool
		moved    bool
		kept     int // pending entries left
	}{
		"a folder inside":               {hide: below},
		"the download":                  {hide: itself},
		"revealed":                      {hide: below, revealed: true, moved: true},
		"nothing":                       {hide: func(string) hiddenDownloadFilter { return hiddenDownloadFilter{} }, moved: true},
		"what is hidden cannot be read": {hide: below, err: errCurtainUnavailable, kept: 1},
	}
	for name, tc := range cases {
		for _, restart := range []bool{false, true} {
			t.Run(name+map[bool]string{true: ", after a restart"}[restart], func(t *testing.T) {
				m := newPendingMove(t)
				ctx := t.Context()
				if err := os.MkdirAll(filepath.Join(m.src, "Extras"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(m.src, "Extras", "two.mkv"), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
				d, err := m.store.Get(ctx, 0, 1)
				if err != nil {
					t.Fatal(err)
				}
				if err := errors.Join(m.store.SetFilePath(ctx, 0, d.ID, m.src), m.store.SetStatus(ctx, 0, d.ID, downloads.StatusCompleted)); err != nil {
					t.Fatal(err)
				}
				if d, err = m.store.Get(ctx, 0, d.ID); err != nil {
					t.Fatal(err)
				}
				list, err := m.pending.List(ctx)
				if err != nil {
					t.Fatal(err)
				}
				var hidden atomic.Bool
				now := func(context.Context, int) (hiddenDownloadFilter, error) {
					if !hidden.Load() {
						return hiddenDownloadFilter{}, nil
					}
					return tc.hide(m.src), tc.err
				}
				tr := transfer.New(1)
				release := blockQueue(t, tr)
				if restart {
					raw, _ := json.Marshal(promotePayload{DownloadID: d.ID, Queued: true, Revealed: tc.revealed})
					if err := m.pending.SetPayload(ctx, list[0].ID, string(raw)); err != nil {
						t.Fatal(err)
					}
					ReconcilePendingTransfers(TransferResume{Pending: m.pending, Tracker: tr, Downloads: m.store, Streamer: streamer.NewForTesting(), HiddenNow: now})
				} else {
					if err := m.pending.Remove(ctx, list[0].ID); err != nil {
						t.Fatal(err)
					}
					info, err := os.Stat(m.src)
					if err != nil {
						t.Fatal(err)
					}
					o := &promoteOpts{store: m.store, s: streamer.NewForTesting(), pending: m.pending, hiddenNow: now, revealed: tc.revealed}
					submitPromotePlans(o, tr, []*promotePlan{{d: d, src: m.src, dst: m.dst, srcInfo: info, files: 1, bytes: 1}})
				}
				hidden.Store(true)
				release()
				if _, err := os.Stat(m.dst); (err == nil) != tc.moved {
					t.Errorf("at the destination: %v, want moved = %v", err, tc.moved)
				}
				if _, err := os.Stat(filepath.Join(m.src, "Extras", "two.mkv")); (err != nil) != tc.moved {
					t.Errorf("at the source: %v, want moved = %v", err, tc.moved)
				}
				if got := m.kept(t); got != tc.kept {
					t.Errorf("pending entries = %d, want %d", got, tc.kept)
				}
			})
		}
	}
}

// A move already begun is finished: half of it is at the destination.
func TestPromote_StartedMoveIsFinishedThoughHidden(t *testing.T) {
	o := &promoteOpts{hiddenNow: func(context.Context, int) (hiddenDownloadFilter, error) {
		return hiddenDownloadFilter{prefixes: []string{"/d"}}, nil
	}}
	d := &downloads.Download{FilePath: "/d/Pack"}
	if err := o.stillVisible(&promotePlan{src: "/d/Pack", resume: true}, d); err != nil {
		t.Errorf("resumed: %v", err)
	}
	if err := o.stillVisible(&promotePlan{src: "/d/Pack"}, d); err == nil {
		t.Error("a move not begun went on")
	}
}

// The hidden paths cannot be read for a moment: the promotion waits, it is not
// taken for one of a hidden download.
func TestPromote_UnreadableHiddenPathsKeepTheEntry(t *testing.T) {
	f := newDLHiddenFixture(t)
	pool := dbtest.NewIsolatedDB(t)
	fav, err := streamer.NewFavorites(pool)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.ExecContext(t.Context(), "DROP TABLE hidden_local_paths"); err != nil {
		t.Fatal(err)
	}
	f.s.SetFavorites(fav)
	o := &promoteOpts{userID: f.alice, hiddenNow: HiddenNow(f.s, f.browser, f.authSt)}
	for path, want := range map[string]error{filepath.Join(f.mount, "movie.mkv"): errCurtainUnavailable, filepath.Join(t.TempDir(), "movie.mkv"): nil} {
		if err := o.stillVisible(&promotePlan{src: path}, &downloads.Download{Name: "Movie", FilePath: path}); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", path, err, want)
		}
	}
	m := newPendingMove(t)
	list, err := m.pending.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	(&promoteOpts{pending: m.pending}).dropSettled(list[0].ID, errCurtainUnavailable)
	if m.kept(t) != 1 {
		t.Error("the entry was dropped")
	}
}

// While the curtain is read again the user cancels, or something else takes the
// destination: nothing is moved, nothing is replaced.
func TestPromote_ChangesDuringTheLastCheck(t *testing.T) {
	for _, what := range []string{"canceled", "destination taken"} {
		t.Run(what, func(t *testing.T) {
			m := newPendingMove(t)
			ctx := t.Context()
			if err := os.WriteFile(m.src, []byte("mine"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(m.store.SetFilePath(ctx, 0, 1, m.src), m.store.SetStatus(ctx, 0, 1, downloads.StatusCompleted)); err != nil {
				t.Fatal(err)
			}
			d, err := m.store.Get(ctx, 0, 1)
			if err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(m.src)
			if err != nil {
				t.Fatal(err)
			}
			tr := transfer.New()
			job := tr.StartFor(0, "movie.mkv", "promote", 1, 4)
			o := &promoteOpts{store: m.store, s: streamer.NewForTesting(), hiddenNow: func(context.Context, int) (hiddenDownloadFilter, error) {
				if what == "canceled" {
					tr.Cancel(job.ID(), 0, true)
				} else if err := os.WriteFile(m.dst, []byte("them"), 0o644); err != nil {
					t.Error(err)
				}
				return hiddenDownloadFilter{}, nil
			}}
			want := map[string]error{"canceled": errPromoteCanceled, "destination taken": errPromoteDestTaken}[what]
			if err := runPromotePlan(o, &promotePlan{d: d, src: m.src, dst: m.dst, srcInfo: info, files: 1, bytes: 4}, job); !errors.Is(err, want) {
				t.Errorf("err = %v, want %v", err, want)
			}
			if got, err := os.ReadFile(m.src); err != nil || string(got) != "mine" {
				t.Errorf("source = %q, %v", got, err)
			}
			if got, _ := os.ReadFile(m.dst); string(got) == "mine" {
				t.Error("the destination was written")
			}
		})
	}
}

// Canceled while what is hidden could not be read: the move is over, it does not
// come back with the next start.
func TestPromote_CanceledWhileUnreadableIsNotResumed(t *testing.T) {
	m := newPendingMove(t)
	ctx := t.Context()
	if err := os.WriteFile(m.src, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(m.store.SetFilePath(ctx, 0, 1, m.src), m.store.SetStatus(ctx, 0, 1, downloads.StatusCompleted)); err != nil {
		t.Fatal(err)
	}
	tr := hgADrainedTracker(t)
	resume := TransferResume{Pending: m.pending, Tracker: tr, Downloads: m.store, Streamer: streamer.NewForTesting()}
	resume.HiddenNow = func(context.Context, int) (hiddenDownloadFilter, error) {
		for _, j := range tr.List(0, true) {
			tr.Cancel(j.ID, 0, true)
		}
		return hiddenDownloadFilter{}, errCurtainUnavailable
	}
	wait := func() {
		if !tr.WaitIdle(ctx) {
			t.Fatal("still running")
		}
	}
	ReconcilePendingTransfers(resume)
	wait()
	if m.kept(t) != 0 {
		t.Error("the canceled move waits for the next start")
	}
	resume.HiddenNow = nil
	ReconcilePendingTransfers(resume)
	wait()
	if got, err := os.ReadFile(m.src); err != nil || string(got) != "mine" {
		t.Errorf("source = %q, %v: the canceled move ran", got, err)
	}
}

// The reveal of the request survives in the entry a restart reads.
func TestPromotePayload_KeepsTheReveal(t *testing.T) {
	o := &promoteOpts{revealed: true}
	pl := decodePromote(transfer.Pending{Payload: o.payload(&promotePlan{d: &downloads.Download{ID: 1}}, true)})
	if !pl.Revealed || !pl.Queued {
		t.Errorf("payload = %+v", pl)
	}
}
