package publicationintent

import (
	"context"
	"testing"
)

// A pack published under a watch-folder sub-folder keeps its card name: the
// folder carrying the pack's own " [<hash8>]", not the sub-folder. A
// user folder that merely looks like a pack folder is not taken for it, and
// a single-file torrent under a sub-folder (no pack folder) is named after
// its file.
func TestPacksNameUnderSubfolders(t *testing.T) {
	store := newPackStore(t)
	ctx := context.Background()
	const other = "0123456789012345678901234567890123456789"
	nested := packIntent(5, packHash, 0, "a", "l")
	nested.RemoteDir = "Movies/Fake [deadbeef]/Big Pack [abcdefab]/d0"
	single := packIntent(5, other, 0, "a", "l")
	single.RemoteDir = "Movies"
	single.DisplayName = "movie.mkv"
	for _, in := range []Intent{nested, single} {
		if _, err := store.Create(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	packs, err := store.Packs(ctx, 5, MaxPacks, nil)
	if err != nil || len(packs) != 2 {
		t.Fatalf("packs %+v err=%v", packs, err)
	}
	names := map[string]string{}
	for _, p := range packs {
		names[p.InfoHash] = p.Folder
	}
	if names[packHash] != "Big Pack [abcdefab]" || names[other] != "movie.mkv" {
		t.Fatalf("pack names %v", names)
	}
	if got, err := store.ForOwnerStandalone(ctx, 5, MaxOwnerList, nil); err != nil || len(got) != 0 {
		t.Fatalf("a sub-folder item is a pack, not standalone: %+v %v", got, err)
	}
}
