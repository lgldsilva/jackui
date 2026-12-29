package publicationintent

import (
	"context"
	"errors"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// An owner sees only their own intents, newest first, up to the limit.
func TestForOwnerListsOnlyTheOwnersIntentsNewestFirst(t *testing.T) {
	store, err := NewPostgresStore(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for i, owner := range []int64{7, 8, 7, 7} {
		in := stagedFixture()
		id := "owner-list-" + string(rune('a'+i))
		in.ID, in.IdempotencyKey, in.AssetID, in.OwnerID = id, "key-"+id, "asset-"+id, owner
		if _, err := store.Create(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.ForOwner(ctx, 7, 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].ID != "owner-list-d" || got[2].ID != "owner-list-a" {
		t.Fatalf("owner 7: %v, want d, c, a", ids(intentsAsCandidates(got)))
	}
	for _, in := range got {
		if in.OwnerID != 7 {
			t.Fatalf("listed another owner's intent %+v", in)
		}
	}
	if got, err := store.ForOwner(ctx, 7, 2, nil); err != nil || len(got) != 2 {
		t.Fatalf("limit 2: %d err=%v", len(got), err)
	}
	if got, err := store.ForOwner(ctx, 99, 10, nil); err != nil || len(got) != 0 {
		t.Fatalf("owner without intents: %d err=%v", len(got), err)
	}
	for name, call := range map[string]func() error{
		"zero limit": func() error { _, err := store.ForOwner(ctx, 7, 0, nil); return err },
		"huge limit": func() error { _, err := store.ForOwner(ctx, 7, MaxOwnerList+1, nil); return err },
		"nil store":  func() error { _, err := (*Store)(nil).ForOwner(ctx, 7, 1, nil); return err },
	} {
		if err := call(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: err=%v, want ErrInvalid", name, err)
		}
	}
}

func intentsAsCandidates(in []Intent) []Candidate {
	out := make([]Candidate, 0, len(in))
	for _, i := range in {
		out = append(out, Candidate{IntentID: i.ID, OwnerID: i.OwnerID})
	}
	return out
}

// A backlog of finished publications newer than the limit must not push an
// older one still in flight off the page; the page stays newest first.
func TestForOwnerKeepsUnfinishedIntentsPastTheLimit(t *testing.T) {
	store, err := NewPostgresStore(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, id := range []string{"backlog-a", "backlog-b", "backlog-c", "backlog-d"} {
		in := stagedFixture()
		in.ID, in.IdempotencyKey, in.AssetID, in.OwnerID = id, "key-"+id, "asset-"+id, 7
		if _, err := store.Create(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"backlog-b", "backlog-c", "backlog-d"} {
		if _, err := store.Cancel(ctx, 7, id); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.ForOwner(ctx, 7, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "backlog-d" || got[1].ID != "backlog-a" || got[1].State != Staged {
		t.Fatalf("limit 2: %v, want backlog-d then the staged backlog-a", ids(intentsAsCandidates(got)))
	}
	all, err := store.ForOwner(ctx, 7, MaxOwnerList, nil)
	if err != nil || len(all) != 4 || all[0].ID != "backlog-d" || all[3].ID != "backlog-a" {
		t.Fatalf("full page: %v err=%v, want d, c, b, a", ids(intentsAsCandidates(all)), err)
	}
}
