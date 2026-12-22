package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// Boot reconcile: a persisted promote (interrupted by a restart) is re-submitted
// and the copy completes — the destination comes to exist and the pending is removed.
func Test_ReconcilePromote_ResumesCopy(t *testing.T) {
	store := hgAStore(t)
	s := streamer.NewForTesting()
	pending, err := transfer.OpenStore(dbtest.NewDB(t))
	if err != nil {
		t.Fatal(err)
	}

	tr := transfer.New()

	src := filepath.Join(t.TempDir(), "movie.mkv")
	dst := filepath.Join(t.TempDir(), "dest", "movie.mkv")
	if err := os.WriteFile(src, []byte("movie-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := store.Create(context.Background(), downloads.Download{InfoHash: hgAValidHash, Magnet: MagnetPrefix + hgAValidHash, Name: "movie.mkv", FilePath: src})
	if err != nil {
		t.Fatal(err)
	}
	_ = store.SetStatus(context.Background(), 0, d.ID, downloads.StatusCompleted)

	payload, _ := json.Marshal(promotePayload{DownloadID: d.ID, UserID: 0, KeepSeeding: false})
	if _, err := pending.Add(context.Background(), transfer.Pending{Kind: "promote", Src: src, Dst: dst, Payload: string(payload)}); err != nil {
		t.Fatal(err)
	}

	ReconcilePendingTransfers(TransferResume{Pending: pending, Tracker: tr, Downloads: store, Streamer: s})

	// The copy runs in the background (tr.Submit → goroutine). Waits for it to finish.
	moved := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(dst); err == nil {
			moved = true
			break
		}
		<-time.After(2 * time.Millisecond) // yields the CPU to the copy goroutine
	}
	if !moved {
		t.Fatal("destination was not created by the reconcile")
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Error("source should have been removed after the move")
	}
	// pending cleared + file_path updated.
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if l, _ := pending.List(context.Background()); len(l) == 0 {
			break
		}
		<-time.After(2 * time.Millisecond) // yields the CPU to the copy goroutine
	}
	if l, _ := pending.List(context.Background()); len(l) != 0 {
		t.Errorf("pending should be empty, got %d", len(l))
	}
	if up, _ := store.Get(context.Background(), 0, d.ID); up == nil || up.FilePath != dst {
		t.Errorf("file_path not updated: %+v", up)
	}
}

// Missing source + present destination = the copy had already completed before the
// crash: reconcile by re-pointing file_path and clear the pending (no re-copy).
func Test_ReconcilePromote_SrcGoneDstPresent(t *testing.T) {
	store := hgAStore(t)
	s := streamer.NewForTesting()
	pending, err := transfer.OpenStore(dbtest.NewDB(t))
	if err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(t.TempDir(), "done.mkv")
	if err := os.WriteFile(dst, []byte("ja-copiado"), 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := store.Create(context.Background(), downloads.Download{InfoHash: hgAValidHash, Magnet: MagnetPrefix + hgAValidHash, Name: "done.mkv", FilePath: "/gone/done.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	_ = store.SetStatus(context.Background(), 0, d.ID, downloads.StatusCompleted)
	payload, _ := json.Marshal(promotePayload{DownloadID: d.ID, UserID: 0})
	_, _ = pending.Add(context.Background(), transfer.Pending{Kind: "promote", Src: "/gone/done.mkv", Dst: dst, Payload: string(payload)})

	ReconcilePendingTransfers(TransferResume{Pending: pending, Tracker: transfer.New(), Downloads: store, Streamer: s})

	if l, _ := pending.List(context.Background()); len(l) != 0 {
		t.Errorf("pending should be cleared, got %d", len(l))
	}
	if up, _ := store.Get(context.Background(), 0, d.ID); up == nil || up.FilePath != dst {
		t.Errorf("file_path should point at the existing destination: %+v", up)
	}
}

// Unknown kind is dropped (does not stall the reconcile queue).
func Test_Reconcile_UnknownKindDropped(t *testing.T) {
	pending, err := transfer.OpenStore(dbtest.NewDB(t))
	if err != nil {
		t.Fatal(err)
	}

	_, _ = pending.Add(context.Background(), transfer.Pending{Kind: "bogus", Src: "a", Dst: "b"})
	ReconcilePendingTransfers(TransferResume{Pending: pending, Tracker: transfer.New(), Downloads: hgAStore(t), Streamer: streamer.NewForTesting()})
	if l, _ := pending.List(context.Background()); len(l) != 0 {
		t.Errorf("unknown kind should be removed, got %d", len(l))
	}
}

func Test_shouldSerialize_Modes(t *testing.T) {
	// serial: forces sequential on any disk.
	if !shouldSerialize(transferModeSerial, "/anything/at/all") {
		t.Error("serial mode should serialize")
	}
	// parallel: never serializes (ignores HDD detection).
	if shouldSerialize(transferModeParallel, "/anything/at/all") {
		t.Error("parallel mode should not serialize")
	}
	// auto / "" : delegates to disk detection — nonexistent path → false.
	if shouldSerialize(transferModeAuto, "/no/such/path-xyz") {
		t.Error("auto on a nonexistent path should be false (non-rotational)")
	}
	if shouldSerialize("", "/no/such/path-xyz") {
		t.Error("empty = auto")
	}
}

func Test_transferMode_NilSafe(t *testing.T) {
	if transferMode(nil) != "" {
		t.Error("transferMode(nil) should be empty")
	}
}

// Pending-intent bookkeeping is deliberately not request-bound.
func TestPendingCtx_IsLiveAndBounded(t *testing.T) {
	ctx := pendingCtx()
	if ctx.Err() != nil {
		t.Fatal("pendingCtx must be live")
	}
	if _, ok := ctx.Deadline(); !ok {
		t.Fatal("pendingCtx must be bounded")
	}
}

// The request that started a promote was checked long before the restart: the
// resume asks again, and without a yes nothing is copied and nothing is lost.
func Test_ReconcilePromote_AsksAgainBeforeResuming(t *testing.T) {
	for name, answer := range map[string]func(context.Context, int) (bool, error){
		"refused": func(context.Context, int) (bool, error) { return false, nil },
		"unknown": func(context.Context, int) (bool, error) { return false, errors.New("database away") },
	} {
		t.Run(name, func(t *testing.T) {
			store := hgAStore(t)
			pending, err := transfer.OpenStore(dbtest.NewDB(t))
			if err != nil {
				t.Fatal(err)
			}
			src := filepath.Join(t.TempDir(), "movie.mkv")
			dst := filepath.Join(t.TempDir(), "dest", "movie.mkv")
			if err := os.WriteFile(src, []byte("movie-content"), 0o644); err != nil {
				t.Fatal(err)
			}
			d, err := store.Create(context.Background(), downloads.Download{UserID: 7, InfoHash: hgAValidHash, Magnet: MagnetPrefix + hgAValidHash, Name: "movie.mkv", FilePath: src})
			if err != nil {
				t.Fatal(err)
			}
			payload, _ := json.Marshal(promotePayload{DownloadID: d.ID, UserID: 7})
			if _, err := pending.Add(context.Background(), transfer.Pending{Kind: "promote", Src: src, Dst: dst, Payload: string(payload)}); err != nil {
				t.Fatal(err)
			}
			asked := 0
			tr := transfer.New()
			ReconcilePendingTransfers(TransferResume{Pending: pending, Tracker: tr, Downloads: store, Streamer: streamer.NewForTesting(),
				Allowed: func(ctx context.Context, uid int) (bool, error) {
					if asked++; uid != 7 {
						t.Errorf("asked about account %d, want the one that started the promote", uid)
					}
					return answer(ctx, uid)
				}})
			if asked != 1 || len(tr.List(0, true)) != 0 {
				t.Fatalf("asked %d times, %d transfer(s) submitted", asked, len(tr.List(0, true)))
			}
			if _, err := os.Stat(src); err != nil {
				t.Errorf("the source must stay where it is: %v", err)
			}
			if _, err := os.Stat(filepath.Dir(dst)); !os.IsNotExist(err) {
				t.Error("nothing may be created at the destination")
			}
			if l, _ := pending.List(context.Background()); len(l) != 1 {
				t.Errorf("the entry must be kept for the next start, got %d", len(l))
			}
		})
	}
}

// A copy that finished before the restart has nothing left to authorize: the
// download row is pointed at where the file already is, whoever the account
// is by now.
func Test_ReconcilePromote_RecordsAFinishedMoveWithoutAsking(t *testing.T) {
	store := hgAStore(t)
	pending, err := transfer.OpenStore(dbtest.NewDB(t))
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "movie.mkv") // already moved away
	dst := filepath.Join(t.TempDir(), "movie.mkv")
	if err := os.WriteFile(dst, []byte("movie-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := store.Create(context.Background(), downloads.Download{InfoHash: hgAValidHash, Magnet: MagnetPrefix + hgAValidHash, Name: "movie.mkv", FilePath: src})
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(promotePayload{DownloadID: d.ID, UserID: d.UserID})
	if _, err := pending.Add(context.Background(), transfer.Pending{Kind: "promote", Src: src, Dst: dst, Payload: string(payload)}); err != nil {
		t.Fatal(err)
	}
	ReconcilePendingTransfers(TransferResume{Pending: pending, Tracker: transfer.New(), Downloads: store, Streamer: streamer.NewForTesting(),
		Allowed: func(context.Context, int) (bool, error) {
			t.Error("nothing is left to copy: the policy has nothing to answer")
			return false, nil
		}})
	if l, _ := pending.List(context.Background()); len(l) != 0 {
		t.Errorf("the finished move must be cleared, %d entry(ies) left", len(l))
	}
	got, err := store.Get(context.Background(), d.UserID, d.ID)
	if err != nil || got == nil || got.FilePath != dst {
		t.Fatalf("download row points at %+v (%v), want %s", got, err, dst)
	}
}

// pendingMove is a promote a restart interrupted: the download row, its source
// file and the persisted intent.
type pendingMove struct {
	store    *downloads.Store
	pending  *transfer.Store
	src, dst string
}

func newPendingMove(t *testing.T) pendingMove {
	t.Helper()
	m := pendingMove{store: hgAStore(t), src: filepath.Join(t.TempDir(), "movie.mkv"), dst: filepath.Join(t.TempDir(), "movie.mkv")}
	var err error
	if m.pending, err = transfer.OpenStore(dbtest.NewDB(t)); err != nil {
		t.Fatal(err)
	}
	d, err := m.store.Create(context.Background(), downloads.Download{InfoHash: hgAValidHash, Magnet: MagnetPrefix + hgAValidHash, Name: "movie.mkv", FilePath: m.src})
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(promotePayload{DownloadID: d.ID, UserID: d.UserID})
	if _, err := m.pending.Add(context.Background(), transfer.Pending{Kind: "promote", Src: m.src, Dst: m.dst, Payload: string(payload)}); err != nil {
		t.Fatal(err)
	}
	return m
}

func (m pendingMove) kept(t *testing.T) int {
	t.Helper()
	l, err := m.pending.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return len(l)
}

// blockQueue fills the tracker's only slot and returns what frees it.
func blockQueue(t *testing.T, tr *transfer.Tracker) (release func()) {
	t.Helper()
	gate, holding := make(chan struct{}), make(chan struct{})
	tr.Submit("ahead", "test", 1, 1, func(j *transfer.Job) { close(holding); <-gate; j.Done() })
	<-holding // whatever is submitted next really waits
	return func() {
		close(gate)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if !tr.WaitIdle(ctx) {
			t.Fatal("the transfer queue did not drain")
		}
	}
}

// A promotion can wait behind other transfers long after it was checked: it
// is asked about again when its copy is about to start.
func Test_ReconcilePromote_AsksAgainWhenTheQueuedCopyStarts(t *testing.T) {
	for name, after := range map[string]error{"revoked": nil, "unknown": errors.New("database away")} {
		t.Run(name, func(t *testing.T) {
			m := newPendingMove(t)
			if err := os.WriteFile(m.src, []byte("movie-content"), 0o644); err != nil {
				t.Fatal(err)
			}
			var changed atomic.Bool
			tr := transfer.New(1)
			release := blockQueue(t, tr)
			ReconcilePendingTransfers(TransferResume{Pending: m.pending, Tracker: tr, Downloads: m.store, Streamer: streamer.NewForTesting(),
				Allowed: func(context.Context, int) (bool, error) {
					if changed.Load() {
						return false, after
					}
					return true, nil
				}})
			changed.Store(true)
			release()
			if _, err := os.Stat(m.src); err != nil {
				t.Errorf("the source must stay where it is: %v", err)
			}
			if _, err := os.Stat(m.dst); !os.IsNotExist(err) {
				t.Error("the file was moved after the permission went away")
			}
			if m.kept(t) != 1 {
				t.Error("the entry must be kept for the next start")
			}
		})
	}
}

// A stat that fails for any reason but "does not exist" says nothing about the
// file: the entry is kept, never read as a finished or a lost move.
func Test_ReconcilePromote_KeepsAnEntryItCannotRead(t *testing.T) {
	loop := func(t *testing.T, path string) {
		t.Helper()
		if err := os.Symlink(path, path); err != nil {
			t.Fatal(err)
		}
	}
	run := func(m pendingMove) {
		ReconcilePendingTransfers(TransferResume{Pending: m.pending, Tracker: transfer.New(), Downloads: m.store, Streamer: streamer.NewForTesting()})
	}
	t.Run("source", func(t *testing.T) {
		m := newPendingMove(t)
		loop(t, m.src)
		run(m)
		if m.kept(t) != 1 {
			t.Fatal("an unreadable source cleared the pending entry")
		}
	})
	t.Run("destination", func(t *testing.T) {
		m := newPendingMove(t)
		loop(t, m.dst) // the source is gone, the destination cannot be read
		run(m)
		if m.kept(t) != 1 {
			t.Fatal("an unreadable destination cleared the pending entry")
		}
	})
	t.Run("record", func(t *testing.T) {
		m := newPendingMove(t)
		if err := os.WriteFile(m.dst, []byte("movie-content"), 0o644); err != nil {
			t.Fatal(err)
		}
		db := dbtest.NewDB(t)
		gone, err := downloads.New(db)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		m.store = gone
		run(m)
		if m.kept(t) != 1 {
			t.Fatal("the entry was cleared although the download row was not re-pointed")
		}
	})
}

// The same for a promotion queued by a request, one job per item or all in one.
func Test_SubmitPromotePlans_AsksWhenTheCopyStarts(t *testing.T) {
	for name, mode := range map[string]string{"parallel": "parallel", "serial": "serial"} {
		t.Run(name, func(t *testing.T) {
			m := newPendingMove(t)
			if err := os.WriteFile(m.src, []byte("movie-content"), 0o644); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(m.src)
			if err != nil {
				t.Fatal(err)
			}
			tr := transfer.New(1)
			release := blockQueue(t, tr)
			var allowed atomic.Bool
			allowed.Store(true)
			o := &promoteOpts{store: m.store, pending: m.pending, concMode: mode,
				allowed: func(context.Context, int) (bool, error) { return allowed.Load(), nil }}
			submitPromotePlans(o, tr, []*promotePlan{{d: &downloads.Download{ID: 1, Name: "movie.mkv"}, src: m.src, dst: m.dst, srcInfo: info, files: 1, bytes: info.Size()}})
			allowed.Store(false)
			release()
			if _, err := os.Stat(m.dst); !os.IsNotExist(err) {
				t.Error("the file was moved after the permission went away")
			}
		})
	}
}
