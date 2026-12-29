package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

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

// The reveal of the request survives in the entry a restart reads.
func TestPromotePayload_KeepsTheReveal(t *testing.T) {
	o := &promoteOpts{revealed: true}
	pl := decodePromote(transfer.Pending{Payload: o.payload(&promotePlan{d: &downloads.Download{ID: 1}}, true)})
	if !pl.Revealed || !pl.Queued {
		t.Errorf("payload = %+v", pl)
	}
}
