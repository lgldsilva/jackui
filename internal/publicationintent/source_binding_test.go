package publicationintent

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// A source tuple binds ONE origin, whoever creates the intent: a newcomer
// naming the tuple with another origin is refused at Create, and the intent
// already bound keeps resolving. The same origin may be named again.
func TestCreateRefusesATupleBoundToAnotherOrigin(t *testing.T) {
	store, err := NewPostgresStore(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	first, err := store.Create(ctx, torrentFixture("bound-1"))
	if err != nil {
		t.Fatal(err)
	}
	thief := torrentFixture("bound-2")
	thief.OwnerID, thief.AssetID = 8, first.AssetID
	thief.Origin.FileIndex++
	if _, err := store.Create(ctx, thief); !errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("another owner binding the tuple to another origin: err=%v, want ErrSourceMismatch", err)
	}
	if _, err := store.Get(ctx, thief.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the refused intent was persisted: err=%v", err)
	}
	if got, err := store.OriginForSource(ctx, refOf(first)); err != nil || got != *first.Origin {
		t.Fatalf("the bound intent's origin=%+v err=%v, want %+v", got, err, *first.Origin)
	}
	same := torrentFixture("bound-3")
	same.OwnerID, same.AssetID = 8, first.AssetID
	if _, err := store.Create(ctx, same); err != nil {
		t.Fatalf("the same origin named again: %v", err)
	}
}

// Neither side of the binding moves after it is checked.
func TestRawSQLCannotMoveTheSourceBinding(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	in, err := store.Create(context.Background(), torrentFixture("bound-raw"))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`UPDATE publication_intent_origins SET file_index = file_index + 1 WHERE intent_id = $1`,
		`UPDATE publication_intents SET source_path = source_path || '.moved' WHERE id = $1`,
		`UPDATE publication_intents SET asset_id = asset_id || '-moved' WHERE id = $1`,
		`UPDATE publication_intents SET asset_version = asset_version || '-moved' WHERE id = $1`,
	} {
		if _, err := db.ExecContext(context.Background(), q, in.ID); err == nil {
			t.Fatalf("%s was accepted", q)
		}
	}
}

// Concurrent Creates binding one tuple to different origins: exactly one
// wins (the check runs under an advisory lock on the tuple).
func TestConcurrentCreatesBindATupleOnce(t *testing.T) {
	store, err := NewPostgresStore(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	const n = 8
	errs := make(chan error, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		in := torrentFixture(fmt.Sprintf("race-%d", i))
		in.OwnerID, in.AssetID = int64(10+i), "asset-raced"
		in.Origin.FileIndex = i
		go func() {
			<-start
			_, err := store.Create(context.Background(), in)
			errs <- err
		}()
	}
	close(start)
	won := 0
	for i := 0; i < n; i++ {
		switch err := <-errs; {
		case err == nil:
			won++
		case !errors.Is(err, ErrSourceMismatch):
			t.Fatalf("a losing Create err=%v, want ErrSourceMismatch", err)
		}
	}
	if won != 1 {
		t.Fatalf("%d Creates bound the tuple, want exactly 1", won)
	}
	ref := refOf(torrentFixture("race-0"))
	ref.AssetID = "asset-raced"
	if _, err := store.OriginForSource(context.Background(), ref); err != nil {
		t.Fatalf("the raced tuple does not resolve: %v", err)
	}
}

// The binding is first-come and outlives the intent that made it: a FAILED
// intent still binds its tuple, so a corrected origin needs a new asset
// version. Pinned on purpose — see 0021's header.
func TestAFailedIntentStillBindsItsTuple(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	wrong, err := store.Create(ctx, torrentFixture("bound-failed"))
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, wrong.ID, nodeLeaseOf(t, db, wrong.SourceNodeID), "worker-f", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Fail(ctx, leaseFor(t, claimed), "wrong origin"); err != nil {
		t.Fatal(err)
	}
	fixed := torrentFixture("bound-fixed")
	fixed.AssetID, fixed.DestinationID = wrong.AssetID, "another-destination"
	fixed.Origin.FileIndex++
	if _, err := store.Create(ctx, fixed); !errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("a corrected origin on the failed intent's tuple: err=%v, want ErrSourceMismatch", err)
	}
	fixed.AssetVersion += "-2"
	if _, err := store.Create(ctx, fixed); err != nil {
		t.Fatalf("the corrected origin under a new asset version: %v", err)
	}
}
