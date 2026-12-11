package publicationintent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func ids(cs []Candidate) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.IntentID)
	}
	return out
}

// A node lists its own unleased, unfinished intents, oldest first, with the
// owner to execute them for — and nothing of another node's, nothing leased,
// nothing finished.
func TestClaimableForNodeListsOnlyWhatAClaimWouldAccept(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	mk := func(id, node string) Intent {
		in := stagedFixture()
		in.ID, in.IdempotencyKey, in.AssetID, in.SourceNodeID, in.OwnerID = id, "key-"+id, "asset-"+id, node, 5
		if id == "claimable-4" {
			in.TargetAccountID = "other@example.com"
		}
		created, err := store.Create(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		return created
	}
	first := mk("claimable-1", "node-stager")
	leased := mk("claimable-2", "node-stager")
	failed := mk("claimable-3", "node-stager")
	last := mk("claimable-4", "node-stager")
	mk("claimable-other", "node-other")

	node := nodeLeaseOf(t, db, "node-stager")
	if _, err := store.Claim(ctx, leased.ID, node, "worker-a", time.Minute); err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, failed.ID, node, "worker-a", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Fail(ctx, leaseFor(t, claimed), "fixture failure"); err != nil {
		t.Fatal(err)
	}

	got, err := store.ClaimableForNode(ctx, "node-stager", 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != (Candidate{IntentID: first.ID, OwnerID: 5, AccountID: first.TargetAccountID}) || got[1].IntentID != last.ID {
		t.Fatalf("claimable=%+v, want [%s %s] with owner 5", got, first.ID, last.ID)
	}
	if got, err := store.ClaimableForNode(ctx, "node-stager", 1, nil); err != nil || len(got) != 1 || got[0].IntentID != first.ID {
		t.Fatalf("limit 1: %v err=%v, want only the oldest", ids(got), err)
	}
	// Excluded ids (a worker's backoff) are skipped, so the limit reaches
	// past them instead of starving newer intents.
	if got, err := store.ClaimableForNode(ctx, "node-stager", 1, []string{first.ID}); err != nil || len(got) != 1 || got[0].IntentID != last.ID {
		t.Fatalf("excluding the oldest: %v err=%v, want [%s]", ids(got), err, last.ID)
	}
	// Excluded accounts (paused by a throttle) are skipped the same way.
	if got, err := store.ClaimableForNodeExcept(ctx, "node-stager", 10, nil, []string{first.TargetAccountID}); err != nil ||
		len(got) != 1 || got[0].IntentID != last.ID || got[0].AccountID != "other@example.com" {
		t.Fatalf("excluding the first account: %+v err=%v, want only [%s]", got, err, last.ID)
	}
	if _, err := store.ClaimableForNodeExcept(ctx, "node-stager", 1, nil, make([]string, MaxExcludedAccounts+1)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("too many excluded accounts: %v", err)
	}
	if got, err := store.ClaimableForNode(ctx, "node-empty", 10, nil); err != nil || len(got) != 0 {
		t.Fatalf("a node with nothing: %v err=%v", ids(got), err)
	}
}

// An expired lease makes the intent claimable again: the worker resumes
// what a dead worker left.
func TestClaimableForNodeIncludesAnExpiredLease(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in, err := store.Create(ctx, stagedFixture())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Claim(ctx, in.ID, nodeLeaseOf(t, db, in.SourceNodeID), "worker-dead", time.Second); err != nil {
		t.Fatal(err)
	}
	if got, _ := store.ClaimableForNode(ctx, in.SourceNodeID, 10, nil); len(got) != 0 {
		t.Fatalf("live lease listed: %v", ids(got))
	}
	// A finished intent whose lease also expired stays out: only the state
	// keeps it out then.
	done := stagedFixture()
	done.ID, done.IdempotencyKey, done.AssetID = "claimable-done", "key-claimable-done", "asset-claimable-done"
	if _, err := store.Create(ctx, done); err != nil {
		t.Fatal(err)
	}
	held, err := store.Claim(ctx, done.ID, nodeLeaseOf(t, db, done.SourceNodeID), "worker-dead", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Fail(ctx, leaseFor(t, held), "finished"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	if got, err := store.ClaimableForNode(ctx, in.SourceNodeID, 10, nil); err != nil || len(got) != 1 || got[0].IntentID != in.ID {
		t.Fatalf("after expiry: %v err=%v, want only the unfinished intent", ids(got), err)
	}
}

func TestClaimableForNodeRefusesInvalidArguments(t *testing.T) {
	store, err := NewPostgresStore(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func() error{
		"bad node": func() error { _, err := store.ClaimableForNode(context.Background(), "Node X", 1, nil); return err },
		"zero":     func() error { _, err := store.ClaimableForNode(context.Background(), "node-a", 0, nil); return err },
		"too many": func() error {
			_, err := store.ClaimableForNode(context.Background(), "node-a", MaxCandidates+1, nil)
			return err
		},
		"too many excluded": func() error {
			_, err := store.ClaimableForNode(context.Background(), "node-a", 1, make([]string, MaxExcluded+1))
			return err
		},
		"nil store": func() error {
			_, err := (*Store)(nil).ClaimableForNode(context.Background(), "node-a", 1, nil)
			return err
		},
	} {
		if err := call(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: err=%v, want ErrInvalid", name, err)
		}
	}
}

// The listing is held to Claim itself: every listed intent — one per
// claimable state — is claimable, and every intent of the node left out
// (leased, verified, failed) is refused by Claim.
func TestClaimableForNodeMatchesWhatClaimAccepts(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	node := nodeLeaseOf(t, db, "node-stager")
	lease := func(in Intent) Lease { return leaseFor(t, in) }
	step := func(in Intent, err error) Intent {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	// drive creates an intent and moves it to `to`, leaving it leased only
	// when keepLease is set.
	drive := func(id string, to State, keepLease bool) Intent {
		in := stagedFixture()
		in.ID, in.IdempotencyKey, in.AssetID = id, "key-"+id, "asset-"+id
		created := step(store.Create(ctx, in))
		cur := step(store.Claim(ctx, created.ID, node, "worker-drive", time.Minute))
		if to != Staged {
			cur = step(store.StartPublishing(ctx, lease(cur)))
		}
		if to == RemoteCreated || to == RemoteVerified {
			cur = step(store.RecordRemoteCreated(ctx, lease(cur), RemoteObject{AccountID: in.TargetAccountID, ObjectID: "obj-" + id, Version: "v-" + id}))
		}
		switch to {
		case RemoteVerified:
			cur = step(store.RecordVerification(ctx, lease(cur), Verification{Method: EvidenceExactVersionFullRead, Algorithm: "sha256", Digest: in.ContentDigest}))
		case Failed:
			cur = step(store.Fail(ctx, lease(cur), "fixture"))
		}
		if !keepLease && cur.Lease != nil {
			if err := store.Release(ctx, lease(cur)); err != nil {
				t.Fatalf("release %s: %v", id, err)
			}
		}
		return cur
	}
	want := map[string]bool{}
	for _, st := range []State{Staged, Publishing, RemoteCreated} {
		want[drive("open-"+string(st), st, false).ID] = true
	}
	excluded := []Intent{drive("leased", Publishing, true), drive("verified", RemoteVerified, false), drive("failed", Failed, false)}

	got, err := store.ClaimableForNode(ctx, "node-stager", MaxCandidates, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("listed %v, want exactly %v", ids(got), want)
	}
	for _, c := range got {
		if !want[c.IntentID] {
			t.Fatalf("listed %s, which is not claimable", c.IntentID)
		}
		if _, err := store.Claim(ctx, c.IntentID, node, "worker-check", time.Minute); err != nil {
			t.Fatalf("a listed intent %s is refused by Claim: %v", c.IntentID, err)
		}
	}
	for _, in := range excluded {
		if _, err := store.Claim(ctx, in.ID, node, "worker-check", time.Minute); !errors.Is(err, ErrLeaseUnavailable) {
			t.Fatalf("Claim of the unlisted %s err=%v, want ErrLeaseUnavailable", in.ID, err)
		}
	}
}
