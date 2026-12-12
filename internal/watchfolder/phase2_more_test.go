package watchfolder

import (
	"context"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/publicationrequest"
)

func heldOne(t *testing.T, e *env, rel string) LedgerRow {
	t.Helper()
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop(rel, doc)
	e.settle()
	rows, err := e.led.ListHeld(context.Background(), 1)
	if err != nil || len(rows) != 1 {
		t.Fatalf("held=%+v err=%v", rows, err)
	}
	return rows[0]
}

func TestHeldItemsView(t *testing.T) {
	e := newEnv(t)
	row := heldOne(t, e, "drive/_review/_seed/Cartoons/a.torrent")
	items, err := e.led.HeldItems(context.Background(), 1)
	if err != nil || len(items) != 1 {
		t.Fatal(err)
	}
	it := items[0]
	if it.ID != row.ID || it.Name != "a.torrent" || it.Alias != "drive" || it.Subdir != "Cartoons" || it.Hold != HoldReview ||
		!it.Seed || it.Starting || it.Files != 2 || it.CreatedAt.IsZero() {
		t.Fatalf("%+v", it)
	}
	if other, _ := e.led.HeldItems(context.Background(), 2); len(other) != 0 {
		t.Fatal("another owner sees nothing")
	}
	_ = e.led.Start(context.Background(), row.ID, 1)
	if items, _ := e.led.HeldItems(context.Background(), 1); len(items) != 1 || !items[0].Starting {
		t.Fatalf("a started item shows as starting: %+v", items)
	}
}

// A started item whose alias was edited to another destination (or is no
// longer a Drive alias) fails instead of publishing elsewhere.
func TestStartedItemAliasEdited(t *testing.T) {
	for name, edit := range map[string]func(*Alias){
		"other destination": func(a *Alias) { a.Logical = "elsewhere" },
		"now local":         func(a *Alias) { a.Kind = "local"; a.Base = "/media" },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			row := heldOne(t, e, "drive/_paused/a.torrent")
			_ = e.led.Start(context.Background(), row.ID, 1)
			a := e.w.cfg.Aliases["drive"]
			edit(&a)
			e.w.cfg.Aliases["drive"] = a
			e.w.Scan(context.Background())
			if len(e.drive) != 0 || e.lastNotice().title != "Watch folder: failed" {
				t.Fatalf("calls %d", len(e.drive))
			}
		})
	}
}

// A transient error keeps the item started; the scan budget stops further
// starts.
func TestStartedItemRetriesAndRespectsTheBudget(t *testing.T) {
	e := newEnv(t)
	row := heldOne(t, e, "drive/_paused/a.torrent")
	_ = e.led.Start(context.Background(), row.ID, 1)
	e.driveResult = func(publicationrequest.DirectBatchRequest) (publicationrequest.BatchProgress, error) {
		return publicationrequest.BatchProgress{}, errBoom
	}
	e.w.Scan(context.Background())
	if items, _ := e.led.HeldItems(context.Background(), 1); len(items) != 1 || !items[0].Starting {
		t.Fatalf("a transient failure stays started: %+v", items)
	}
	e.w.runStarted(context.Background(), e.now.Add(-time.Second)) // budget spent
	if len(e.drive) != 1 {
		t.Fatalf("no run past the deadline: %d", len(e.drive))
	}
}

func TestHoldNeedsALiveClaim(t *testing.T) {
	e := newEnv(t)
	if err := e.led.Hold(context.Background(), "0000000000000000", "magnet:?", HoldPaused, false); err == nil {
		t.Fatal("holding an unknown token must fail")
	}
	if _, err := e.w.hold(context.Background(), job{token: "0000000000000000", route: Route{Paused: true}}, Alias{}, Item{}); err == nil {
		t.Fatal("hold must report the ledger error")
	}
}

func TestModifierLabels(t *testing.T) {
	local, drive := Alias{Kind: "local"}, Alias{Kind: "drive"}
	got := modifierLabels(Route{Review: true, Seed: true}, local)
	if len(got) != 2 || got[0] != "paused for review" || got[1] != "keeps seeding" {
		t.Fatalf("%v", got)
	}
	if got := modifierLabels(Route{Paused: true}, local); len(got) != 1 || got[0] != "paused" {
		t.Fatalf("%v", got)
	}
	if got := modifierLabels(Route{Paused: true}, drive); len(got) != 0 {
		t.Fatalf("a held Drive item says so in its own message: %v", got)
	}
}
