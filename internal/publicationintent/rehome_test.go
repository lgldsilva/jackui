package publicationintent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func swarmOn(t *testing.T, store *Store, id, node string) Intent {
	t.Helper()
	in := stagedFixture()
	in.ID, in.IdempotencyKey, in.AssetID, in.SourceNodeID, in.OwnerID = id, "key-"+id, "asset-"+id, node, 7
	in.SourcePath = "swarm/" + id + "/0"
	created, err := store.Create(context.Background(), in)
	if err != nil {
		t.Fatalf("create %s: %v", id, err)
	}
	return created
}

// A cancelled swarm intent moves to the node asked for now, and is then
// claimed there and only there.
func TestRestageOnMovesACancelledSwarmIntent(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := swarmOn(t, store, "rehome-1", "arm")
	if _, err := store.RestageOn(ctx, 7, in.ID, Placement{Node: "homelab"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("RestageOn of a live intent err=%v, want ErrConflict", err)
	}
	if _, err := store.Cancel(ctx, 7, in.ID); err != nil {
		t.Fatal(err)
	}
	moved, err := store.RestageOn(ctx, 7, in.ID, Placement{Node: "homelab", Target: "homelab"})
	if err != nil || moved.SourceNodeID != "homelab" || moved.TargetNodeID != "homelab" || moved.State != Staged || moved.Failure != "" {
		t.Fatalf("moved = %+v, %v", moved, err)
	}
	if got, _ := store.ClaimableForNode(ctx, "arm", 10, nil); len(got) != 0 {
		t.Fatalf("arm still lists the moved intent: %v", ids(got))
	}
	if _, err := store.Claim(ctx, in.ID, nodeLeaseOf(t, db, "homelab"), "homelab-publisher", time.Minute); err != nil {
		t.Fatalf("homelab claim after the move: %v", err)
	}
}

func TestRestageOnRefusals(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := swarmOn(t, store, "rehome-2", "arm")
	if _, err := store.Cancel(ctx, 7, in.ID); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		owner int64
		id    string
		at    Placement
		want  error
	}{
		"bad node":            {owner: 7, id: in.ID, at: Placement{Node: "Bad"}, want: ErrInvalid},
		"target not node":     {owner: 7, id: in.ID, at: Placement{Node: "homelab", Target: "arm"}, want: ErrInvalid},
		"no owner":            {owner: 0, id: in.ID, at: Placement{Node: "homelab"}, want: ErrInvalid},
		"another owner":       {owner: 8, id: in.ID, at: Placement{Node: "homelab"}, want: ErrNotFound},
		"unknown publication": {owner: 7, id: "nope", at: Placement{Node: "homelab"}, want: ErrNotFound},
	} {
		if _, err := store.RestageOn(ctx, tc.owner, tc.id, tc.at); !errors.Is(err, tc.want) {
			t.Fatalf("%s: err=%v, want %v", name, err, tc.want)
		}
	}
	// A cancelled LOCAL intent reads the node's own disk: it never moves.
	local := stagedFixture()
	local.ID, local.IdempotencyKey, local.AssetID, local.SourceNodeID, local.OwnerID = "rehome-local", "key-l", "asset-l", "arm", 7
	if _, err := store.Create(ctx, local); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Cancel(ctx, 7, local.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RestageOn(ctx, 7, local.ID, Placement{Node: "homelab"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("local intent err=%v, want ErrConflict", err)
	}
}

// The 0031 trigger keeps source_node_id immutable for raw SQL too, except a
// cancelled, unleased swarm intent with no remote object being restaged.
func TestSourceNodeMovesOnlyForACancelledSwarmIntent(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := swarmOn(t, store, "rehome-raw", "arm")
	move := `UPDATE publication_intents SET source_node_id='homelab', state='staged', failure=NULL WHERE id=$1`
	if _, err := db.ExecContext(ctx, move, in.ID); err == nil {
		t.Fatal("a staged intent changed node through raw SQL")
	}
	if _, err := store.Cancel(ctx, 7, in.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE publication_intents SET source_node_id='homelab' WHERE id=$1`, in.ID); err == nil {
		t.Fatal("a cancelled intent changed node without being restaged")
	}
	if _, err := db.ExecContext(ctx, move, in.ID); err != nil {
		t.Fatalf("restaging a cancelled swarm intent on another node: %v", err)
	}
}
