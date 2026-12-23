package handlers

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// The file has moved and its row could not follow: that is a failure, and the entry
// stays so that the next start records where the file is.
func Test_Promote_RowNotUpdatedKeepsTheEntry(t *testing.T) {
	old := httpshared.AfterMoveTimeout
	httpshared.AfterMoveTimeout = 100 * time.Millisecond
	t.Cleanup(func() { httpshared.AfterMoveTimeout = old })
	for _, keepSeeding := range []bool{true, false} {
		pool := dbtest.NewDB(t)
		dbtest.SeedUsers(t, pool, 1)
		store, err := downloads.New(pool)
		if err != nil {
			t.Fatal(err)
		}
		pending, err := transfer.OpenStore(pool)
		if err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(t.TempDir(), "film.mkv")
		if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		d, err := store.Create(t.Context(), downloads.Download{UserID: 1, InfoHash: map[bool]string{true: "aa", false: "bb"}[keepSeeding], FilePath: src, Magnet: "m"})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetStatus(t.Context(), 1, d.ID, downloads.StatusCompleted); err != nil {
			t.Fatal(err)
		}
		o := &promoteOpts{store: store, s: streamer.NewForTesting(), sharedDir: t.TempDir(), userID: 1, id: d.ID, pending: pending, keepSeeding: keepSeeding}
		plan, err := promotePreparePlan(o)
		if err != nil {
			t.Fatal(err)
		}
		if err := addPendingPromote(o, plan); err != nil {
			t.Fatal(err)
		}
		tr := transfer.New(1)
		claim, err := store.ClaimFiles(t.Context()) // a removal of other files
		if err != nil {
			t.Fatal(err)
		}
		startPlans(o, tr, []*promotePlan{plan})
		var job transfer.Snapshot
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
			if job = tr.List(0, true)[0]; job.Error != "" || job.Status == transfer.StatusDone || time.Now().After(end) {
				break
			}
		}
		claim.Release()
		if job.Error == "" {
			t.Errorf("keepSeeding %v: the job reports success: %+v", keepSeeding, job)
		}
		if list, err := pending.List(t.Context()); err != nil || len(list) != 1 {
			t.Fatalf("keepSeeding %v: entries = %+v, %v", keepSeeding, list, err)
		}
		ReconcilePendingTransfers(TransferResume{Pending: pending, Downloads: store, Tracker: tr, Streamer: o.s})
		if got, err := store.Get(t.Context(), 1, d.ID); err != nil || got.FilePath != plan.dst {
			t.Errorf("keepSeeding %v: after the next start: %+v, %v", keepSeeding, got, err)
		}
		if list, _ := pending.List(t.Context()); len(list) != 0 {
			t.Errorf("keepSeeding %v: entries left: %+v", keepSeeding, list)
		}
	}
}
