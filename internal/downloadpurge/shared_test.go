package downloadpurge

import (
	"context"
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

// What auto-promote put in the library for an *arr is the row's own.
func TestShared_AutoPromoted(t *testing.T) {
	f := newFixture(t)
	f.cfg.SharedDir, f.cfg.PerUser = filepath.Join(f.dl, "..", "shared"), true
	p := f.file("../shared/tv/Show/e1.mkv")
	ctx := context.Background()
	d, err := f.st.Create(ctx, downloads.Download{UserID: me, InfoHash: hash("a"), FilePath: p, Magnet: "m", Category: "tv", Source: downloads.SourceArr})
	f.must(err)
	f.must(f.st.SetCompletionDest(ctx, me, d.ID, filepath.Dir(p)))
	f.must(f.st.SetStatus(ctx, me, d.ID, downloads.StatusCompleted))
	f.wantTorrents(f.remove(d), Torrent{InfoHash: hash("a"), DeletedFiles: 1, Kept: []Kept{}})
	f.want(false, filepath.Dir(p))
	f.want(true, filepath.Join(f.cfg.SharedDir, "tv"))
}

// Paths that name no file of the row: nothing is looked for.
func TestShared_NothingPlaced(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Dir(f.file("a/Pack/e1.mkv"))
	queued := f.row(me, hash("a"), 0, filepath.Join(dir, "e1.mkv"), downloads.StatusPaused)
	rep := f.remove(queued, f.done(me, hash("b"), 0, dir), f.done(me, hash("c"), 0, "relative.mkv"))
	f.wantTorrents(rep, Torrent{InfoHash: hash("a"), Kept: kept(ReasonNotPlaced, 0)},
		Torrent{InfoHash: hash("b"), Kept: kept(ReasonNotPlaced, 0)}, Torrent{InfoHash: hash("c"), Kept: kept(ReasonNotPlaced, 0)})
	f.want(true, filepath.Join(dir, "e1.mkv"))
}

// Hundreds of rows of one pack, removed at once.
func TestShared_BigPack(t *testing.T) {
	f := newFixture(t)
	rows := make([]*downloads.Download, 0, 300)
	for i := range cap(rows) {
		name := filepath.Join("a/Pack", "e"+string(rune('a'+i%26)), "f"+string(rune('a'+i/26))+".mkv")
		rows = append(rows, f.done(me, hash("a"), i, f.file(name)))
	}
	f.wantTorrents(f.remove(rows...), Torrent{InfoHash: hash("a"), DeletedFiles: len(rows), Kept: []Kept{}})
}
