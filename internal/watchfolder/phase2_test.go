package watchfolder

import (
	"context"
	"errors"
	"testing"

	"github.com/lgldsilva/jackui/internal/downloads"
)

func TestRouteAcceptsPhase2Modifiers(t *testing.T) {
	r, _ := parseRoute("drive/_review/_seed/Cartoons/_paused/a.torrent")
	if r.Reason != "" || !r.Review || !r.Seed || !r.Paused || r.Subdir() != "Cartoons" {
		t.Fatalf("%+v", r)
	}
	if r, _ := parseRoute("drive/_later/a.torrent"); r.Reason != ReasonModifierUnsupported {
		t.Fatalf("an unknown modifier still fails: %+v", r)
	}
}

// Local: _review adds paused (the user confirms by resuming), _seed keeps
// it seeding once completed.
func TestLocalReviewAndSeed(t *testing.T) {
	e := newEnv(t)
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("homelab/_review/_seed/a.torrent", doc)
	e.settle()
	rows := e.rows()
	if len(rows) != 1 || rows[0].Status != downloads.StatusPaused || !rows[0].SeedAfter {
		t.Fatalf("rows=%+v", rows)
	}
}

// Drive _paused/_review: held (no batch), the file leaves, the owner starts
// it from Downloads and the next scan publishes it.
func TestDriveHeldThenStarted(t *testing.T) {
	e := newEnv(t)
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("drive/_paused/_seed/Cartoons/a.torrent", doc)
	e.settle()
	if len(e.drive) != 0 || !e.exists(e.today()+"/a.torrent") || e.lastNotice().title != "Watch folder: held" {
		t.Fatalf("a held drop must not publish yet (calls %d)", len(e.drive))
	}
	held, err := e.led.ListHeld(context.Background(), 1)
	if err != nil || len(held) != 1 || held[0].Hold != HoldPaused || !held[0].Seed || held[0].Subdir != "Cartoons" || held[0].State != StateHeld {
		t.Fatalf("held=%+v err=%v", held, err)
	}
	if err := e.led.Start(context.Background(), held[0].ID, 2); !errors.Is(err, ErrHeldNotFound) {
		t.Fatalf("another user cannot start it: %v", err)
	}
	if err := e.led.Start(context.Background(), held[0].ID, 1); err != nil {
		t.Fatal(err)
	}
	if err := e.led.Start(context.Background(), held[0].ID, 1); !errors.Is(err, ErrHeldNotFound) {
		t.Fatalf("starting twice: %v", err)
	}
	e.w.Scan(context.Background())
	if len(e.drive) != 1 || !e.drive[0].seed || e.drive[0].req.Subdir != "Cartoons" || e.drive[0].req.TargetNode != "edge-1" || !e.drive[0].req.All {
		t.Fatalf("the started item must publish: %+v", e.drive)
	}
	if n := e.lastNotice(); n.title != "Watch folder: added" {
		t.Fatalf("got %+v", n)
	}
	if held, _ := e.led.ListHeld(context.Background(), 1); len(held) != 0 {
		t.Fatalf("no longer held: %+v", held)
	}
}

func TestHeldRedropIsDuplicateAndDiscardAllowsRedrop(t *testing.T) {
	e := newEnv(t)
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("drive/_review/a.torrent", doc)
	e.settle()
	e.drop("drive/_review/b.torrent", doc)
	e.settle()
	if !e.exists(e.today() + "/b.duplicate.torrent") {
		t.Fatal("a held torrent is not held twice")
	}
	held, _ := e.led.ListHeld(context.Background(), 1)
	if len(held) != 1 || held[0].Hold != HoldReview {
		t.Fatalf("held=%+v", held)
	}
	if err := e.led.Discard(context.Background(), held[0].ID, 1); err != nil {
		t.Fatal(err)
	}
	if err := e.led.Discard(context.Background(), held[0].ID, 1); !errors.Is(err, ErrHeldNotFound) {
		t.Fatalf("discarding twice: %v", err)
	}
	e.drop("drive/c.torrent", doc)
	e.settle()
	if len(e.drive) != 1 || !e.exists(e.today()+"/c.torrent") {
		t.Fatal("a discarded torrent can be dropped again")
	}
}

// A started item whose alias is gone fails (no batch); with Drive off it
// fails drive_disabled.
func TestStartedItemWithoutAliasOrDrive(t *testing.T) {
	e := newEnv(t)
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("drive/_paused/a.torrent", doc)
	e.settle()
	held, _ := e.led.ListHeld(context.Background(), 1)
	_ = e.led.Start(context.Background(), held[0].ID, 1)
	e.w.cfg.Drive = nil
	e.w.Scan(context.Background())
	if n := e.lastNotice(); n.title != "Watch folder: failed" {
		t.Fatalf("got %+v", n)
	}
	if held, _ := e.led.ListHeld(context.Background(), 1); len(held) != 0 {
		t.Fatalf("held=%+v", held)
	}
}

// A duplicate row records nothing the watcher added: once the owner's own
// download is gone a re-drop adds it.
func TestDuplicateRowDoesNotBlockLaterDrops(t *testing.T) {
	e := newEnv(t)
	doc, hash := torrentDoc(t, "Pack", 2)
	own, err := e.store.Create(context.Background(), downloads.Download{UserID: 1, InfoHash: hash, FileIndex: 0, FilePath: "x", FileSize: 1,
		Name: "x", Magnet: "magnet:?xt=urn:btih:" + hash})
	if err != nil {
		t.Fatal(err)
	}
	e.drop("homelab/a.torrent", doc)
	e.settle()
	if !e.exists(e.today() + "/a.duplicate.torrent") {
		t.Fatal("setup: duplicate")
	}
	if err := e.store.Delete(context.Background(), 1, own.ID); err != nil {
		t.Fatal(err)
	}
	e.drop("homelab/b.torrent", doc)
	e.settle()
	if rows := e.rows(); len(rows) != 1 || rows[0].FileIndex != downloads.FileIndexWholeTorrent {
		t.Fatalf("rows=%+v", rows)
	}
}

// The metainfo cache is only written for a drop this scan really adds.
func TestMetainfoSavedOnlyForFreshClaims(t *testing.T) {
	e := newEnv(t)
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("drive/_paused/a.torrent", doc)
	e.settle()
	e.drop("drive/b.torrent", doc)
	e.settle()
	if len(e.rec.saved) != 1 {
		t.Fatalf("saved %d times", len(e.rec.saved))
	}
}
