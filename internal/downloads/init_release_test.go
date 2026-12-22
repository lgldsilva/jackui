package downloads

import (
	"bytes"
	"context"
	"sync"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/streamer"
)

const packName = "RacePack"

// raceFixture is a worker over a real, offline torrent client that already
// holds the metadata of a two-file pack, so an init activates it at once.
type raceFixture struct {
	store *Store
	w     *Worker
	s     *streamer.Streamer
	hash  metainfo.Hash
	// onAccess runs inside the init, before (call 1) and after (call 2) it
	// activated the torrent: the destination check is asked at both points.
	onAccess func(call int)
}

func newRaceFixture(t *testing.T) *raceFixture {
	t.Helper()
	const size = 1 << 14
	piece := metainfo.HashBytes(bytes.Repeat([]byte("r"), size))
	ib, err := bencode.Marshal(metainfo.Info{
		Name: packName, PieceLength: size, Pieces: append(piece.Bytes(), piece.Bytes()...),
		Files: []metainfo.FileInfo{{Path: []string{"a.mkv"}, Length: size}, {Path: []string{"b.mkv"}, Length: size}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var raw bytes.Buffer
	if err := (&metainfo.MetaInfo{InfoBytes: ib}).Write(&raw); err != nil {
		t.Fatal(err)
	}
	f := &raceFixture{store: dlwNewStore(t)}
	dir := t.TempDir()
	if f.s, err = streamer.NewOfflineForTesting(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.s.Client().Close() })
	hex, _, err := f.s.ImportTorrentBytes(raw.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	f.hash = hashFromHex(t, hex)
	var mu sync.Mutex
	calls := 0
	f.w = NewWorker(WorkerConfig{
		Store: f.store, Streamer: f.s, DataDir: dir,
		DownloadAllowed: func(context.Context, int, string, string, bool) bool {
			mu.Lock()
			calls++
			n := calls
			mu.Unlock()
			if f.onAccess != nil {
				f.onAccess(n)
			}
			return true
		},
	})
	return f
}

// add creates a downloading row, as the tick lists it.
func (f *raceFixture) add(t *testing.T, userID, fileIndex int) Download {
	t.Helper()
	ctx := context.Background()
	d, err := f.store.Create(ctx, Download{
		UserID: userID, InfoHash: f.hash.HexString(), FileIndex: fileIndex,
		Magnet: "magnet:?xt=urn:btih:" + f.hash.HexString(), Name: packName,
	})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := f.store.PromoteToDownloading(ctx, d.ID); err != nil || !ok {
		t.Fatalf("promote: %v, %v", ok, err)
	}
	if d, err = f.store.Get(ctx, userID, d.ID); err != nil {
		t.Fatal(err)
	}
	return *d
}

// remove deletes the rows the way the API does: the database, then the worker.
func (f *raceFixture) remove(t *testing.T, rows ...Download) {
	t.Helper()
	for _, d := range rows {
		if err := f.store.Delete(context.Background(), d.UserID, d.ID); err != nil {
			t.Error(err)
		}
		f.w.Remove(d.ID, d.InfoHash)
	}
}

// reconcile is the tick's pass over rows it listed earlier; it waits for the
// inits that pass started.
func (f *raceFixture) reconcile(rows ...Download) {
	for _, g := range GroupRows(rows) {
		f.w.reconcileGroup(g)
	}
	f.w.doneWG.Wait()
}

func (f *raceFixture) wantLoaded(t *testing.T, want bool) {
	t.Helper()
	if got := f.s.IsActive(f.hash); got != want {
		t.Fatalf("torrent active = %v, want %v", got, want)
	}
}

func (f *raceFixture) tracked(id int) bool {
	f.w.mu.Lock()
	defer f.w.mu.Unlock()
	return f.w.tracked[id] != nil
}

// The tick listed the rows, then they were removed, then the tick reached them.
func TestInitRace_RowsRemovedAfterTheTickListedThem(t *testing.T) {
	for name, files := range map[string][]int{"single": {0}, "whole": {FileIndexWholeTorrent}, "group": {0, 1}} {
		t.Run(name, func(t *testing.T) {
			f := newRaceFixture(t)
			inits := 0
			f.onAccess = func(int) { inits++ }
			var rows []Download
			for _, i := range files {
				rows = append(rows, f.add(t, 1, i))
			}
			f.remove(t, rows...)
			f.reconcile(rows...)
			f.wantLoaded(t, false)
			if inits != 0 {
				t.Fatal("an init started for removed rows")
			}
		})
	}
}

// Only the removed member leaves the group: its sibling still downloads.
func TestInitRace_RemovedMemberLeavesTheGroup(t *testing.T) {
	f := newRaceFixture(t)
	a, b := f.add(t, 1, 0), f.add(t, 1, 1)
	f.remove(t, a)
	f.reconcile(a, b)
	f.wantLoaded(t, true)
	if f.tracked(a.ID) || !f.tracked(b.ID) {
		t.Fatalf("tracked: removed=%v sibling=%v", f.tracked(a.ID), f.tracked(b.ID))
	}
}

// The removal lands while the init runs: Remove finds no torrent to drop yet
// (call 1), or the init still guards it (call 2).
func TestInitRace_RemovalDuringTheInitReleasesTheTorrent(t *testing.T) {
	for name, files := range map[string][]int{"single": {0}, "whole": {FileIndexWholeTorrent}, "group": {0, 1}} {
		for _, call := range []int{1, 2} {
			t.Run(name+map[int]string{1: "/before activation", 2: "/after activation"}[call], func(t *testing.T) {
				f := newRaceFixture(t)
				var rows []Download
				for _, i := range files {
					rows = append(rows, f.add(t, 1, i))
				}
				f.s.RegisterDownload(packName) // as the boot does for unfinished rows
				f.onAccess = func(n int) {
					if n == call {
						f.remove(t, rows...)
					}
				}
				f.reconcile(rows...)
				f.wantLoaded(t, false)
				if f.s.IsDownloadProtected(packName) {
					t.Fatal("the removed download still protects the torrent")
				}
			})
		}
	}
}

// A row deleted by the Transmission RPC or another node never reaches Remove:
// the tick cancels its init instead.
func TestInitRace_DeletedRowWithoutRemove(t *testing.T) {
	f := newRaceFixture(t)
	d := f.add(t, 1, 0)
	f.onAccess = func(n int) {
		if n == 1 {
			_ = f.store.Delete(context.Background(), 1, d.ID)
			f.w.untrackVanished(map[int]bool{}, nil)
		}
	}
	f.reconcile(d)
	f.wantLoaded(t, false)
}

// An aborted init must not stop a torrent somebody else still needs.
func TestInitRace_AbortedInitSparesOtherUsers(t *testing.T) {
	ctx := context.Background()
	cases := map[string]func(t *testing.T, f *raceFixture){
		"another user's download": func(t *testing.T, f *raceFixture) { f.add(t, 2, 1) },
		"another row on this torrent as its alternative source": func(t *testing.T, f *raceFixture) {
			f.w.mu.Lock()
			f.w.tracked[9999] = &trackedDL{id: 9999, hash: f.hash, name: "Other"}
			f.w.mu.Unlock()
		},
		"a seed from Drive": func(t *testing.T, f *raceFixture) {
			d := f.add(t, 2, 1)
			if _, err := f.store.db.ExecContext(ctx, `UPDATE downloads SET status='completed', keep_seeding=true WHERE id=?`, d.ID); err != nil {
				t.Fatal(err)
			}
			f.s.PinSeed(f.hash)
		},
		"a finished download of a seed tracker": func(t *testing.T, f *raceFixture) {
			d := f.add(t, 2, 1)
			if err := f.store.SetStatus(ctx, 2, d.ID, StatusCompleted); err != nil {
				t.Fatal(err)
			}
			f.w.matchesSeed = func(h metainfo.Hash) bool { return h == f.hash }
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := newRaceFixture(t)
			d := f.add(t, 1, 0)
			setup(t, f)
			f.onAccess = func(n int) {
				if n == 1 {
					_ = f.store.Delete(ctx, 1, d.ID)
					f.w.untrackVanished(map[int]bool{9999: true}, nil)
				}
			}
			f.reconcile(d)
			f.wantLoaded(t, true)
		})
	}
}

// Someone pressed play while the init ran.
func TestInitRace_AbortedInitSparesAPlayingStream(t *testing.T) {
	f := newRaceFixture(t)
	d := f.add(t, 1, 0)
	f.onAccess = func(n int) {
		if n == 2 {
			f.s.AcquireViewer(f.hash)
			f.remove(t, d)
		}
	}
	f.reconcile(d)
	f.wantLoaded(t, true)
}

// A pause or preemption cancels an init too, but the row still exists.
func TestInitRace_CancelledInitOfALiveRowKeepsTheTorrent(t *testing.T) {
	f := newRaceFixture(t)
	d := f.add(t, 1, 0)
	f.onAccess = func(n int) {
		if n == 1 {
			f.w.preemptActive(d)
		}
	}
	f.reconcile(d)
	f.wantLoaded(t, true)
}
