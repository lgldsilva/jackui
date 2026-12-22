package downloads

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

// Refusing to start a download must not touch a torrent that is there for
// someone else: no drop, no priority lowered.
func TestAdmitTarget_RefusalLeavesTheTorrentAlone(t *testing.T) {
	w, store, tor := offlineWorker(t)
	st, h, ctx, rec := w.streamer, tor.InfoHash(), context.Background(), &dropRecorder{}
	w.drop = rec.drop
	w.space.free = func(string) (int64, bool) { return 0, true }
	st.RegisterDownload(tor.Name())                       // as at boot, for a row paused half-way
	tor.Files()[0].SetPriority(torrent.PiecePriorityHigh) // someone is watching it
	tor.Piece(tor.NumPieces() - 1).SetPriority(torrent.PiecePriorityNow)
	for _, idx := range []int{FileIndexWholeTorrent, 0} {
		d := prioRow(t, store, 1, h.HexString(), idx)
		setDownloading(t, store, d)
		gen := w.registerGroupPending(Group{Members: []Download{d}}, func() {})
		if _, _, ok := w.initTarget(withInitGen(ctx, gen), &d, h, tor); ok {
			t.Fatalf("index %d admitted without space", idx)
		}
		wantRow(t, store, d, StatusPaused)
	}
	wantPrio(t, tor.Files(), 0, torrent.PiecePriorityHigh, "the viewer's")
	if got := tor.Piece(tor.NumPieces() - 1).State().Priority; got != torrent.PiecePriorityNow {
		t.Errorf("a piece someone wants is now %v", got)
	}
	if calls := rec.calls(); len(calls) != 0 || len(w.pending) != 0 {
		t.Errorf("dropped %v, %d pending", calls, len(w.pending))
	}
	// Nothing holds the handle: an explicit stop is accepted, so the idle
	// reaper, which honours the same protections, takes it.
	if err := st.DropSeed(h); err != nil {
		t.Errorf("the refused torrent is held by %v", err)
	}
}

// An init cancelled or replaced while it verified must not start its target.
func TestInitTarget_StaleInitWantsNothing(t *testing.T) {
	store := dlwNewStore(t)
	w := dlwNewWorker(t, store, t.TempDir(), "")
	tor, files, hashHex := prioPack(t)
	d := prioRow(t, store, 1, hashHex, FileIndexWholeTorrent)
	one := prioRow(t, store, 1, hashHex, 1)
	setDownloading(t, store, d, one)
	gen := w.registerGroupPending(Group{Members: []Download{d}}, func() {})
	oneGen := w.registerGroupPending(Group{Members: []Download{one}}, func() {})
	cancelled, cancel := context.WithCancel(withInitGen(context.Background(), gen))
	cancel()
	for name, ctx := range map[string]context.Context{
		"cancelled": cancelled, "replaced": withInitGen(context.Background(), gen+100),
	} {
		fake := &fakeWhole{length: 100}
		if _, _, ok := w.initTarget(ctx, &d, tor.InfoHash(), fake); ok || fake.downloadAll != 0 {
			t.Errorf("%s: admitted %v, DownloadAll ran %d times", name, ok, fake.downloadAll)
		}
		if w.admitTarget(ctx, spaceTarget{hash: tor.InfoHash(), rows: []Download{d}}) {
			t.Errorf("%s: admitted for no live row", name)
		}
	}
	// Cancelled between the space check and the marking.
	fake := &fakeWhole{length: 100}
	w.space.free = func(string) (int64, bool) {
		w.mu.Lock()
		w.clearPendingLocked(d.ID)
		w.mu.Unlock()
		return 0, false
	}
	if w.startWhole(withInitGen(context.Background(), gen), d, tor.InfoHash(), fake) || fake.downloadAll != 0 {
		t.Error("a row cancelled during the space check was started")
	}
	// The deadline ran out first, which hides the cancel from ctx.
	expired, stop := context.WithDeadline(withInitGen(context.Background(), oneGen), time.Now().Add(-time.Second))
	defer stop()
	w.claimAndWant(expired, one.ID, tor.InfoHash(), files[1])
	wantPrio(t, files, 1, torrent.PiecePriorityNormal, "an expired deadline is not a cancel")
	files[1].SetPriority(torrent.PiecePriorityNone)
	w.mu.Lock()
	w.clearPendingLocked(one.ID)
	w.mu.Unlock()
	w.claimAndWant(expired, one.ID, tor.InfoHash(), files[1])
	wantPrio(t, files, 1, torrent.PiecePriorityNone, "its init was cancelled")
	w.trackMember(expired, one, tor, files[1], "Pack", tor.InfoHash())
	if len(w.tracked) != 0 {
		t.Error("a cancelled member was tracked")
	}
}

// The space asked for is what is missing, on the filesystem the row writes to.
func TestAdmitTarget_AsksTheRowsOwnDestination(t *testing.T) {
	store := dlwNewStore(t)
	dl := t.TempDir()
	w := dlwNewWorker(t, store, t.TempDir(), dl)
	d := prioRow(t, store, 1, "aa", FileIndexWholeTorrent)
	setDownloading(t, store, d)
	var asked []string
	w.space.free = func(dir string) (int64, bool) { asked = append(asked, dir); return 0, true }
	complete := &fakeWhole{length: 100, completed: 100}
	if !w.startWhole(context.Background(), d, metainfo.Hash{}, complete) || len(asked) != 0 {
		t.Fatalf("a complete torrent needs no space (asked %v)", asked)
	}
	if w.startWhole(context.Background(), d, metainfo.Hash{}, &fakeWhole{length: 100, completed: 40}) {
		t.Fatal("admitted without space")
	}
	if len(asked) != 1 || asked[0] != filepath.Clean(dl) {
		t.Fatalf("asked %v, want the destination %s", asked, dl)
	}
	if got := wantRow(t, store, d, StatusPaused).Error; got != "disk full: 0 B free on "+dl+", 60 B needed" {
		t.Fatalf("reason = %q", got)
	}
	if n, err := store.RequeueForUser(context.Background(), 1); err != nil || n != 1 {
		t.Fatalf("resume all = %d, %v", n, err)
	}
	if got := wantRow(t, store, d, StatusQueued).Error; got != "" {
		t.Fatalf("resume all kept the reason %q", got)
	}
}
