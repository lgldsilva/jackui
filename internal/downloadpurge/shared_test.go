package downloadpurge

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/downloads"
)

func (f *fixture) unfinished(user int, hash string, index int, dest string) *downloads.Download {
	f.t.Helper()
	d := f.row(user, hash, index, "", downloads.StatusPaused)
	f.must(f.st.SetCompletionDest(context.Background(), user, d.ID, dest))
	return d
}

// The piece cache is one per torrent: another user's unfinished row holds it.
func TestShared_CacheOfAnUnfinishedRow(t *testing.T) {
	f := newFixture(t)
	h := f.torrent("Pack", "e1.mkv", "e2.mkv")
	cached := f.file("../cache/Pack/e1.mkv")
	mine := f.unfinished(me, h, 0, filepath.Join(f.dl, "a", "Pack"))
	theirs := f.unfinished(other, h, whole, filepath.Join(f.dl, "b", "Pack"))
	f.wantTorrents(f.remove(mine), Torrent{InfoHash: h, Kept: kept(ReasonInUse, 1)})
	f.must(f.st.Delete(context.Background(), other, theirs.ID))
	f.wantTorrents(f.remove(f.unfinished(me, h, 0, filepath.Join(f.dl, "a", "Pack"))), Torrent{InfoHash: h, DeletedFiles: 1, Kept: []Kept{}})
	f.want(false, cached)
}

// An archived row of the same torrent is left out and keeps only its own file, and
// the stubs beside the wanted files go with the last row.
func TestShared_ArchivedSibling(t *testing.T) {
	f := newFixture(t)
	h := f.torrent("Pack", "e1.mkv", "sub/e2.mkv", "e3.mkv")
	dest := filepath.Join(f.dl, "a", "Pack")
	e1, e2, stub := f.file("a/Pack/e1.mkv"), f.file("a/Pack/sub/e2.mkv"), f.file("a/Pack/e3.mkv.part")
	a, b := f.unfinished(me, h, 0, dest), f.unfinished(me, h, 1, dest)
	_, err := f.st.SetArchivedScoped(context.Background(), me, b.ID, false, true)
	f.must(err)
	f.wantTorrents(f.remove(a), Torrent{InfoHash: h, DeletedFiles: 1, Kept: []Kept{}})
	f.want(true, e2, stub)
	f.wantTorrents(f.remove(b), Torrent{InfoHash: h, DeletedFiles: 2, Kept: []Kept{}})
	f.want(false, e1, e2, stub, dest)
}

// Two torrents in one folder: only what the other one has there stays, also when
// it gets there through another name of the folder.
func TestShared_FolderOfTwoTorrents(t *testing.T) {
	f := newFixture(t)
	h := f.torrent("Pack", "e1.mkv", "e2.mkv")
	e1, e2 := f.file("a/Pack/e1.mkv"), f.file("a/Pack/e2.mkv")
	f.done(other, f.torrent("Pack", "e2.mkv", "x.mkv"), whole, filepath.Dir(e1))
	f.wantTorrents(f.remove(f.done(me, h, whole, filepath.Dir(e1))), Torrent{InfoHash: h, DeletedFiles: 1, Kept: kept(ReasonInUse, 1)})
	f.want(false, e1)
	f.want(true, e2)
}

// Paths that name no file of the row: nothing is looked for.
func TestShared_NothingPlaced(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Dir(f.file("a/Pack/e1.mkv"))
	queued := f.row(me, f.film("a"), 0, filepath.Join(dir, "e1.mkv"), downloads.StatusPaused)
	rep := f.remove(queued, f.done(me, f.film("b"), 0, dir), f.done(me, f.film("c"), 0, "relative.mkv"))
	f.wantTorrents(rep, Torrent{InfoHash: f.film("a"), Kept: kept(ReasonNotPlaced, 0)},
		Torrent{InfoHash: f.film("b"), Kept: kept(ReasonNotPlaced, 0)}, Torrent{InfoHash: f.film("c"), Kept: kept(ReasonNotPlaced, 0)})
	f.want(true, filepath.Join(dir, "e1.mkv"))
}

// Hundreds of rows of one pack, removed at once.
func TestShared_BigPack(t *testing.T) {
	f := newFixture(t)
	names := make([]string, 300)
	for i := range names {
		names[i] = fmt.Sprintf("s%02d/e%02d.mkv", i/26, i%26)
	}
	h, rows := f.torrent("Pack", names...), make([]*downloads.Download, 0, len(names))
	for i, name := range names {
		rows = append(rows, f.done(me, h, i, f.file("a/Pack/"+name)))
	}
	f.wantTorrents(f.remove(rows...), Torrent{InfoHash: h, DeletedFiles: len(rows), Kept: []Kept{}})
}
