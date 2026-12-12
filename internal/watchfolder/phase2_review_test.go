package watchfolder

import (
	"context"
	"os"
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationrequest"
)

// A started item runs even while the share is away, and can be discarded
// while it waits; a discard during its run is kept.
func TestStartedItemsRunWithoutTheFolderAndCanBeDiscarded(t *testing.T) {
	e := newEnv(t)
	row := heldOne(t, e, "drive/_paused/a.torrent")
	_ = e.led.Start(context.Background(), row.ID, 1)
	if err := os.RemoveAll(e.dir); err != nil {
		t.Fatal(err)
	}
	e.w.Scan(context.Background())
	if len(e.drive) != 1 {
		t.Fatalf("a started item needs no folder: %d calls", len(e.drive))
	}

}

func TestStartedItemCanBeDiscardedBeforeItRuns(t *testing.T) {
	e := newEnv(t)
	row := heldOne(t, e, "drive/_review/b.torrent")
	_ = e.led.Start(context.Background(), row.ID, 1)
	if err := e.led.Discard(context.Background(), row.ID, 1); err != nil {
		t.Fatalf("a started item can be discarded: %v", err)
	}
	e.w.Scan(context.Background())
	if len(e.drive) != 0 {
		t.Fatal("a discarded item never runs")
	}
}

func TestDiscardDuringARunWins(t *testing.T) {
	e := newEnv(t)
	row := heldOne(t, e, "drive/_paused/a.torrent")
	_ = e.led.Start(context.Background(), row.ID, 1)
	e.driveResult = func(publicationrequest.DirectBatchRequest) (publicationrequest.BatchProgress, error) {
		_ = e.led.Discard(context.Background(), row.ID, 1) // the owner discards mid-run
		return publicationrequest.BatchProgress{Total: 2, Done: 2, Created: 2}, nil
	}
	e.w.Scan(context.Background())
	got, _, err := e.led.ByToken(context.Background(), row.Token)
	if err != nil || got.State != StateFailed || got.Reason != ReasonDiscarded {
		t.Fatalf("the discard must stay: %+v %v", got, err)
	}
}
