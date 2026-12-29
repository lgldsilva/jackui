package publicationintent

import (
	"context"
	"testing"
)

// A pack seeds whole or not at all and why it does not may be recorded on one
// file: left out of the listing, that file still stops the ones shown.
func TestPackBlockedByAFileLeftOut(t *testing.T) {
	store := newPackStore(t)
	ctx := context.Background()
	var ids []string
	for i := range 3 {
		in, err := store.Create(ctx, packIntent(5, packHash, i, "a", "l"))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, in.ID)
	}
	set := func(id, reason string) {
		t.Helper()
		if _, err := store.db.ExecContext(ctx, `UPDATE publication_intents SET seed_requested = true, seed_error = $2 WHERE id = $1`, id, reason); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, hidden, shown string
		only                []string
		errors              int
		reason              string
	}{
		{"refusal on the file left out", "the tracker refused", "", ids[1:], 1, "the tracker refused"},
		{"reason naming a path", "lstat /mnt/secret: no", "", ids[1:], 1, ""},
		{"empty file", SeedErrorEmptyFile, "", ids[1:], 0, ""},
		{"error on a file shown", "hidden one", "shown one", ids[1:], 1, "shown one"},
		{"everything shown", "the tracker refused", "", nil, 1, "the tracker refused"},
	} {
		set(ids[0], tc.hidden)
		set(ids[1], tc.shown)
		packs, err := store.Packs(ctx, 5, MaxPacks, tc.only)
		if err != nil || len(packs) != 1 || packs[0].SeedErrors != tc.errors || packs[0].SeedReason != tc.reason {
			t.Errorf("%s: %+v, %v; want %d %q", tc.name, packs, err, tc.errors, tc.reason)
		}
	}
	// Archived, it no longer asks to seed.
	set(ids[1], "")
	set(ids[0], "the tracker refused")
	if _, err := store.Archive(ctx, 5, ids[0]); err != nil {
		t.Fatal(err)
	}
	if packs, err := store.Packs(ctx, 5, MaxPacks, ids[1:]); err != nil || packs[0].SeedErrors != 0 {
		t.Errorf("archived: %+v, %v", packs, err)
	}
}
