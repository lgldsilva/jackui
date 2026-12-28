package publicationintent

import (
	"context"
	"testing"
)

// A listing told which intents it may show counts and pages those alone; the rest
// does not use up its limit, and an empty list is not "all".
func TestListingsOfNamedIntents(t *testing.T) {
	store := newPackStore(t)
	ctx := context.Background()
	var ids []string
	for i := range 4 {
		in, err := store.Create(ctx, packIntent(5, packHash, i, "a", "l"))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, in.ID)
	}
	if _, err := store.Create(ctx, packIntent(9, packHash, 0, "a", "l")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Archive(ctx, 5, ids[0]); err != nil {
		t.Fatal(err)
	}

	known, err := store.OwnerIdentities(ctx, 5, "")
	if err != nil || len(known) != 4 || known[0].ID != ids[0] || known[0].SourcePath == "" || known[0].AssetVersion != packHash ||
		known[0].TargetAccountID != "a" || known[0].DestinationID != "l" || known[0].RemoteDir == "" || known[0].DisplayName == "" {
		t.Fatalf("identities (archived one included) = %+v, %v", known, err)
	}
	if other, err := store.OwnerIdentities(ctx, 5, "ffff"); err != nil || len(other) != 0 {
		t.Fatalf("another torrent = %v, %v", other, err)
	}
	if _, err := store.OwnerIdentities(ctx, 0, ""); err == nil {
		t.Fatal("owner 0 accepted")
	}

	packs, err := store.Packs(ctx, 5, MaxPacks, ids[2:])
	if err != nil || len(packs) != 1 || packs[0].Total != 2 || packs[0].Archived != 0 {
		t.Fatalf("packs = %+v, %v", packs, err)
	}
	if packs, err := store.Packs(ctx, 5, MaxPacks, []string{}); err != nil || len(packs) != 0 {
		t.Fatalf("emptied pack still listed: %+v, %v", packs, err)
	}
	key := PackKey{InfoHash: packHash, AccountID: "a", LogicalID: "l"}
	page, err := store.PackPage(ctx, 5, key, PackAll, 0, 2, ids[2:])
	if err != nil || len(page) != 2 || page[0].ID == ids[0] || page[1].ID == ids[1] {
		t.Fatalf("page = %+v, %v", page, err)
	}
	if all, err := store.ForOwner(ctx, 5, 1, ids[:1]); err != nil || len(all) != 1 || all[0].ID != ids[0] {
		t.Fatalf("list = %+v, %v", all, err)
	}
}
