package publicationintent

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// More torrents than one Packs listing shows: the oldest is still found, and so
// is a cancelled file; another owner's never is.
func TestFilesOfLeavesNothingOut(t *testing.T) {
	store := newPackStore(t)
	ctx := t.Context()
	hashes := make([]string, MaxPacks+1)
	for i := range hashes {
		hashes[i] = fmt.Sprintf("%06x%034d", i+1, 0) // packIntent names the row after the first six
		if _, err := store.Create(ctx, packIntent(5, hashes[i], 0, "a", "l")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.CancelPack(ctx, 5, PackKey{InfoHash: hashes[0], AccountID: "a", LogicalID: "l"}); err != nil {
		t.Fatal(err)
	}
	got, err := store.FilesOf(ctx, 5, hashes, nil)
	if err != nil || len(got) != len(hashes) {
		t.Fatalf("%d files, %v; want %d", len(got), err, len(hashes))
	}
	one, err := store.FilesOf(ctx, 5, []string{strings.ToUpper(hashes[0])}, nil)
	if err != nil || len(one) != 1 || one[0].State != Failed || one[0].AccountID != "a" || one[0].LogicalID != "l" || !slices.Contains(got, one[0]) {
		t.Fatalf("cancelled file = %+v, %v", one, err)
	}
	if got, err := store.FilesOf(ctx, 6, hashes, nil); err != nil || len(got) != 0 {
		t.Fatalf("another owner sees %d files, %v", len(got), err)
	}
	for _, bad := range [][]string{nil, make([]string, MaxFilesLookup+1)} {
		if _, err := store.FilesOf(ctx, 5, bad, nil); !errors.Is(err, ErrInvalid) {
			t.Errorf("%d hashes: %v", len(bad), err)
		}
	}
}
