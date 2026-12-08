package publicationintent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// The owner cancels a publication that has not reached the provider's
// remote identity yet: it ends failed ("cancelled") and any lease is gone,
// so the worker's next renewal or commit loses the CAS and stops.
func TestPostgresCancelEndsAPendingIntent(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in, err := store.Create(ctx, torrentFixture("pub-cancel"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Cancel(ctx, in.OwnerID+1, in.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another owner's cancel: err=%v, want ErrNotFound", err)
	}
	out, err := store.Cancel(ctx, in.OwnerID, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if out.State != Failed || out.Failure != CancelledFailure || out.Lease != nil || out.Revision <= in.Revision {
		t.Fatalf("cancelled intent=%+v, want failed/%s without a lease at a new revision", out, CancelledFailure)
	}
	if _, err := store.Cancel(ctx, in.OwnerID, in.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("second cancel: err=%v, want ErrConflict", err)
	}
	if _, err := store.Cancel(ctx, in.OwnerID, "pub-missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown id: err=%v, want ErrNotFound", err)
	}
}

// A claimed intent is cancelled too; the worker's lease is fenced out.
func TestPostgresCancelFencesTheWorkersLease(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in, err := store.Create(ctx, torrentFixture("pub-cancel-claimed"))
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, in.ID, nodeLeaseOf(t, db, in.SourceNodeID), "worker-a", time.Minute)
	if err != nil || claimed.Lease == nil {
		t.Fatalf("claim: %+v %v", claimed, err)
	}
	lease := *claimed.Lease
	if _, err := store.Cancel(ctx, claimed.OwnerID, claimed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Renew(ctx, lease, time.Minute); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("renew after cancel: err=%v, want ErrLeaseLost", err)
	}
}
