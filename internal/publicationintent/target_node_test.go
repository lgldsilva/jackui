package publicationintent

// A user-picked node (migration 0031): an intent sent to a node runs there
// and nowhere else; an automatic one runs on the node that received it.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func createOn(t *testing.T, store *Store, id, source, target string) Intent {
	t.Helper()
	in := stagedFixture()
	in.ID, in.IdempotencyKey, in.AssetID, in.SourceNodeID, in.TargetNodeID, in.OwnerID = id, "key-"+id, "asset-"+id, source, target, 7
	created, err := store.Create(context.Background(), in)
	if err != nil {
		t.Fatalf("create %s: %v", id, err)
	}
	return created
}

func TestTargetNodeIsClaimedOnlyByThatNode(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	onArm := createOn(t, store, "target-arm", "arm", "arm")
	auto := createOn(t, store, "target-auto", "homelab", "")
	if onArm.TargetNodeID != "arm" || auto.TargetNodeID != "" {
		t.Fatalf("created targets = %q, %q; want arm and automatic", onArm.TargetNodeID, auto.TargetNodeID)
	}
	if got, err := store.Get(ctx, onArm.ID); err != nil || got.TargetNodeID != "arm" || got.SourceNodeID != "arm" {
		t.Fatalf("Get = %+v, %v; want target and source arm", got, err)
	}

	homelab, arm := nodeLeaseOf(t, db, "homelab"), nodeLeaseOf(t, db, "arm")
	if got, err := store.ClaimableForNode(ctx, "homelab", 10, nil); err != nil || len(got) != 1 || got[0].IntentID != auto.ID {
		t.Fatalf("homelab claimable = %v, %v; want only the automatic intent", ids(got), err)
	}
	if got, err := store.ClaimableForNode(ctx, "arm", 10, nil); err != nil || len(got) != 1 || got[0].IntentID != onArm.ID {
		t.Fatalf("arm claimable = %v, %v; want only the arm intent", ids(got), err)
	}
	if _, err := store.Claim(ctx, onArm.ID, homelab, "homelab-publisher", time.Minute); !errors.Is(err, ErrNodeMismatch) {
		t.Fatalf("homelab claiming the arm intent err=%v, want ErrNodeMismatch", err)
	}
	if _, err := store.Claim(ctx, auto.ID, arm, "arm-publisher", time.Minute); !errors.Is(err, ErrNodeMismatch) {
		t.Fatalf("arm claiming homelab's automatic intent err=%v, want ErrNodeMismatch", err)
	}
	claimed, err := store.Claim(ctx, onArm.ID, arm, "arm-publisher", time.Minute)
	if err != nil || claimed.TargetNodeID != "arm" || claimed.Lease == nil {
		t.Fatalf("arm claim = %+v, %v; want a lease on the arm intent", claimed, err)
	}
	if _, err := store.Claim(ctx, auto.ID, homelab, "homelab-publisher", time.Minute); err != nil {
		t.Fatalf("homelab claiming its automatic intent: %v", err)
	}
	list, err := store.ForOwner(ctx, 7, 10, nil)
	if err != nil || len(list) != 2 {
		t.Fatalf("ForOwner = %d, %v", len(list), err)
	}
	for _, in := range list {
		if want := map[string]string{onArm.ID: "arm", auto.ID: ""}[in.ID]; in.TargetNodeID != want {
			t.Fatalf("ForOwner %s target = %q, want %q", in.ID, in.TargetNodeID, want)
		}
	}
}

// A target that is not the source node could never be claimed: refused by
// Create, and by the 0031 CHECK for raw SQL.
func TestTargetNodeMustBeTheSourceNode(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := stagedFixture()
	in.SourceNodeID, in.TargetNodeID = "homelab", "arm"
	if _, err := store.Create(ctx, in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Create with target != source err=%v, want ErrInvalid", err)
	}
	created := createOn(t, store, "target-raw", "homelab", "")
	if _, err := db.ExecContext(ctx, `UPDATE publication_intents SET target_node_id='arm' WHERE id=$1`, created.ID); err == nil {
		t.Fatal("raw UPDATE to a target that is not the source node was accepted")
	}
	if _, err := db.ExecContext(ctx, `UPDATE publication_intents SET target_node_id='homelab' WHERE id=$1`, created.ID); err != nil {
		t.Fatalf("raw UPDATE to the source node itself: %v", err)
	}
}
