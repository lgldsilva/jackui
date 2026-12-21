package publicationintent

import (
	"context"
	"slices"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// OwnerRowsAfter must page one owner's whole intent set in bounded keyset
// reads (the file manager's drive source) — including past MaxOwnerList —
// excluding other owners' and archived rows.
func TestOwnerRowsAfterPagesEveryIntentOfOneOwner(t *testing.T) {
	store, err := NewPostgresStore(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for i, owner := range []int64{7, 7, 7, 8, 7} {
		in := stagedFixture()
		id := "owner-page-" + string(rune('a'+i))
		in.ID, in.IdempotencyKey, in.AssetID, in.OwnerID = id, "key-"+id, "asset-"+id, owner
		if _, err := store.Create(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Archive(ctx, 7, "owner-page-e"); err != nil {
		t.Fatal(err)
	}

	var ids []string
	var after string
	pages := 0
	for {
		page, err := store.OwnerRowsAfter(ctx, 7, after, 2)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		for _, in := range page {
			ids = append(ids, in.ID)
			after = in.ID
			if in.OwnerID != 7 {
				t.Fatalf("paged another owner's intent: %+v", in)
			}
			if in.Archived() {
				t.Fatalf("archived intent came back: %+v", in)
			}
		}
		if len(page) < 2 {
			break
		}
	}
	if pages != 2 || !slices.Equal(ids, []string{"owner-page-a", "owner-page-b", "owner-page-c"}) {
		t.Fatalf("pages=%d ids=%v, want a,b,c in ascending id order (archived e excluded, other owner excluded)", pages, ids)
	}
	if got, err := store.OwnerRowsAfter(ctx, 99, "", 10); err != nil || len(got) != 0 {
		t.Fatalf("unknown owner: intents=%d err=%v", len(got), err)
	}
	if got, err := store.OwnerRowsAfter(ctx, 7, "", 0); err != nil || len(got) != 0 {
		t.Fatalf("non-positive limit must answer empty: intents=%d err=%v", len(got), err)
	}
}
