package transmissionrpc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// A remaining row can reach the data through a name that enters the
// removed folder below its top.
func TestRemoveRefs_AliasEntersBelowTheTarget(t *testing.T) {
	f := newRemoveFixture(t)
	hash := f.torrent("Pack", "e1.mkv", "sub/e2.mkv")
	e1, e2 := f.file("alice/Pack/e1.mkv"), f.file("alice/Pack/sub/e2.mkv")
	alias := f.symlink(filepath.Dir(e2), filepath.Join(f.dl, "alias"))
	mine := f.row(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole, FilePath: filepath.Dir(e1), Name: "Pack"})
	f.row(downloads.Download{UserID: 2, InfoHash: hashOf('b'), FileIndex: 0, FilePath: filepath.Join(alias, "e2.mkv")})
	f.remove(mine.ID)
	f.wantKept(e2)
	f.wantGone(e1)
}

// Rows of one torrent removed one request at a time.
func TestRemoveRefs_PerFileRowsInSeparateRequests(t *testing.T) {
	f := newRemoveFixture(t)
	hash := f.torrent("Pack", "e1.mkv", "e2.mkv")
	e1, e2 := f.file("alice/Pack/e1.mkv"), f.file("alice/Pack/e2.mkv")
	a := f.row(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: 0, FilePath: e1})
	b := f.row(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: 1, FilePath: e2})
	f.remove(a.ID)
	f.wantGone(e1)
	f.wantKept(e2)
	f.remove(b.ID)
	f.wantGone(e2)
}

// Each user has an own copy of the same torrent.
func TestRemoveRefs_SeparateCopiesOfOneTorrent(t *testing.T) {
	f := newRemoveFixture(t)
	hash := f.torrent("Pack", "e1.mkv")
	mine, theirs := f.file("alice/Pack/e1.mkv"), f.file("bob/Pack/e1.mkv")
	a := f.row(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole, FilePath: filepath.Dir(mine), Name: "Pack"})
	f.row(downloads.Download{UserID: 2, InfoHash: hash, FileIndex: whole, FilePath: filepath.Dir(theirs), Name: "Pack"})
	f.remove(a.ID)
	f.wantGone(mine)
	f.wantKept(theirs)
}

// A deduplicated row outlives the download that fetched its file, and then
// nothing proves JackUI fetched it: the file stays.
func TestRemoveRefs_LinkedRowRemovedAfterItsOwner(t *testing.T) {
	f := newRemoveFixture(t)
	file := f.file("alice/film.mkv")
	owner := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: file})
	linked := f.linked(hashOf('b'), file)
	f.remove(owner.ID)
	f.wantKept(file)
	f.remove(linked.ID)
	f.wantKept(file)
}

// A linked row alone proves nothing about who created the file.
func TestRemoveRefs_LinkedRowAloneKeepsTheFile(t *testing.T) {
	f := newRemoveFixture(t)
	file := f.file("alice/film.mkv")
	f.remove(f.linked(hashOf('b'), file).ID)
	f.wantKept(file)
}

// A row left at a root by the old set-location names only its own torrent's
// files there, and one carrying the folder its client sent names none.
func TestRemoveRefs_RowsAtARootDoNotPinTheRest(t *testing.T) {
	f := newRemoveFixture(t)
	file := f.file("alice/film.mkv")
	f.row(downloads.Download{UserID: 2, InfoHash: f.torrent("Pack", "e1.mkv"), FileIndex: whole, FilePath: f.dl})
	if _, err := f.st.Create(context.Background(), downloads.Download{UserID: 2, InfoHash: hashOf('c'), Magnet: "m",
		FilePath: filepath.Join(f.dl, "alice")}); err != nil {
		t.Fatal(err)
	}
	f.remove(f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: file}).ID)
	f.wantGone(file)
}

// A folder that also holds what is not the torrent's keeps that.
func TestRemoveRefs_ForeignFilesInTheFolderSurvive(t *testing.T) {
	f := newRemoveFixture(t)
	hash := f.torrent("Filmes", "cd1/a.mkv", "a.nfo")
	mine := []string{f.file("Filmes/cd1/a.mkv"), f.file("Filmes/a.nfo")}
	renamed := f.file("Filmes/Other (2020)/Other (2020).mkv")
	d := f.row(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole, FilePath: filepath.Join(f.dl, "Filmes"), Name: "Filmes"})
	f.remove(d.ID)
	f.wantGone(mine...)
	f.wantGone(filepath.Join(f.dl, "Filmes", "cd1"))
	f.wantKept(renamed)
}

// Without the metainfo nothing says which files are the torrent's.
func TestRemoveRefs_FolderWithoutMetainfoIsKept(t *testing.T) {
	f := newRemoveFixture(t)
	file := f.file("alice/Pack/e1.mkv")
	f.remove(f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: whole, FilePath: filepath.Dir(file), Name: "Pack"}).ID)
	f.wantKept(file)
}

// What auto-promote placed in the library is the *arr's to delete; what
// somebody promoted by hand is not.
func TestRemoveRefs_AutoPromotedArrDownload(t *testing.T) {
	f := newRemoveFixture(t)
	ctx := context.Background()
	hash := f.torrent("Show", "e1.mkv")
	auto := f.fileAt(filepath.Join(f.shared, "tv", "Show", "e1.mkv"))
	manual := f.fileAt(filepath.Join(f.shared, "tv", "Manual", "film.mkv"))
	other := f.fileAt(filepath.Join(f.shared, "tv", "Other", "x.mkv"))
	elsewhere := f.fileAt(filepath.Join(f.shared, "movies", "Film", "y.mkv"))
	a := f.row(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole, FilePath: filepath.Dir(auto), Name: "Show", Category: "tv", Source: downloads.SourceArr})
	b := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('b'), FileIndex: 0, FilePath: manual, Category: "tv", Source: downloads.SourceArr})
	c := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('c'), FileIndex: 0, FilePath: other, Category: "tv"})
	// Frozen under movies, relabelled since (what an *arr does after importing).
	e := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('d'), FileIndex: 0, FilePath: elsewhere, Category: "movies", Source: downloads.SourceArr})
	f.call("torrent-set", sysIdent, map[string]interface{}{"ids": []interface{}{float64(e.ID)}, "labels": []interface{}{"movies-imported"}})
	for id, dest := range map[int]string{e.ID: filepath.Dir(elsewhere), a.ID: filepath.Dir(auto), b.ID: filepath.Join(f.dl, "tv", "Manual"), c.ID: filepath.Dir(other)} {
		if err := f.st.SetCompletionDest(ctx, 1, id, dest); err != nil {
			t.Fatal(err)
		}
	}
	f.remove(a.ID, b.ID, c.ID, e.ID)
	f.wantGone(auto, filepath.Dir(auto), elsewhere, filepath.Dir(elsewhere))
	f.wantKept(manual, other, filepath.Join(f.shared, "movies"))
}

// Without a category auto-promote uses the library itself.
func TestRemoveRefs_AutoPromotedWithoutCategory(t *testing.T) {
	f := newRemoveFixture(t)
	file := f.fileAt(filepath.Join(f.shared, "Film", "film.mkv"))
	d := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: file, Source: downloads.SourceArr})
	if err := f.st.SetCompletionDest(context.Background(), 1, d.ID, filepath.Dir(file)); err != nil {
		t.Fatal(err)
	}
	f.remove(d.ID)
	f.wantGone(filepath.Dir(file))
	f.wantKept(f.shared)
}

// The frozen folder is a torrent's own only directly in the library or in one of
// its category folders.
func TestRemoveRefs_LibraryFoldersAreNotATorrents(t *testing.T) {
	f := newRemoveFixture(t)
	var ids []int
	var files []string
	for i, dir := range []string{"", "tv", "tv/Set/Show"} {
		file := f.fileAt(filepath.Join(f.shared, dir, "e1.mkv"))
		d := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: i, FilePath: file, Category: "tv", Source: downloads.SourceArr})
		if err := f.st.SetCompletionDest(context.Background(), 1, d.ID, filepath.Dir(file)); err != nil {
			t.Fatal(err)
		}
		ids, files = append(ids, d.ID), append(files, file)
	}
	f.remove(ids...)
	f.wantKept(files...)
}

// An unfinished download leaves .part files, in the destination or in
// the cache.
func TestRemoveRefs_UnfinishedDownloadLeavesNoPartFiles(t *testing.T) {
	f := newRemoveFixture(t)
	hash, single := f.torrent("Pack", "e1.mkv", "e2.mkv"), f.torrent("film.mkv")
	dest := filepath.Join(f.dl, "alice", "Pack")
	parts := []string{f.file("alice/Pack/e1.mkv"), f.file("alice/Pack/e2.mkv.part"), f.fileAt(filepath.Join(f.data, "film.mkv.part"))}
	a := f.unfinished(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: 0, FilePath: filepath.Join(f.data, "Pack", "e1.mkv")}, downloads.StatusPaused, dest)
	b := f.unfinished(downloads.Download{UserID: 1, InfoHash: single, FileIndex: 0, FilePath: filepath.Join(f.data, "film.mkv")}, downloads.StatusPaused, filepath.Join(f.dl, "alice", "film.mkv"))
	f.remove(a.ID, b.ID)
	f.wantGone(parts...)
	f.wantGone(dest)
}

// Rows are only deleted once every row could be read.
func TestRemoveRefs_UnreadableRowAbortsBeforeDeleting(t *testing.T) {
	f := newRemoveFixture(t)
	file := f.file("alice/film.mkv")
	d := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: file})
	f.row(downloads.Download{UserID: 2, InfoHash: hashOf('b'), FileIndex: 0, FilePath: file})
	f.exec(`ALTER TABLE downloads ALTER COLUMN name DROP NOT NULL`, `UPDATE downloads SET name=NULL WHERE user_id=2`)
	t.Cleanup(func() {
		f.exec(`UPDATE downloads SET name='' WHERE name IS NULL`, `ALTER TABLE downloads ALTER COLUMN name SET NOT NULL`)
	})
	if resp := f.removeAs(sysIdent, []interface{}{float64(d.ID)}); resp.Result == "success" {
		t.Error("want an error: a row could not be read")
	}
	if !f.hasRow(d.ID) {
		t.Error("the row was deleted although the others could not be read")
	}
	f.wantKept(file)
}

// Rows sharing a folder protect only the files their own torrent has there.
func TestRemoveRefs_OnlyTheFilesARowNeedsStay(t *testing.T) {
	f := newRemoveFixture(t)
	pack, other := f.torrent("Pack", "e1.mkv", "e2.mkv", "e3.mkv"), f.torrent("Other", "e3.mkv", "x.mkv")
	e1, e2, e3 := f.file("alice/Pack/e1.mkv"), f.file("alice/Pack/e2.mkv"), f.file("alice/Pack/e3.mkv")
	dir := filepath.Dir(e1)
	mine := f.row(downloads.Download{UserID: 1, InfoHash: pack, FileIndex: whole, FilePath: dir})
	f.unfinished(downloads.Download{UserID: 1, InfoHash: pack, FileIndex: 1}, downloads.StatusPaused, dir)
	f.row(downloads.Download{UserID: 2, InfoHash: other, FileIndex: whole, FilePath: dir})
	f.remove(mine.ID)
	f.wantGone(e1)
	f.wantKept(e2, e3)
}

// A finished file whose last rename is pending still counts as used.
func TestRemoveRefs_PartFileOfAFinishedRow(t *testing.T) {
	f := newRemoveFixture(t)
	part := f.file("alice/film.mkv.part")
	row := downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: filepath.Join(f.dl, "alice", "film.mkv")}
	mine := f.row(row)
	row.UserID = 2
	theirs := f.row(row)
	f.remove(mine.ID)
	f.wantKept(part)
	f.remove(theirs.ID)
	f.wantGone(part)
}

// The piece cache is one per torrent, whoever downloads it.
func TestRemoveRefs_CacheSharedWithAnUnfinishedRow(t *testing.T) {
	f := newRemoveFixture(t)
	hash := f.torrent("Pack", "e1.mkv")
	cached := f.fileAt(filepath.Join(f.data, "Pack", "e1.mkv"))
	mk := func(user int, name string) int {
		return f.unfinished(downloads.Download{UserID: user, InfoHash: hash, FileIndex: whole}, downloads.StatusPaused, filepath.Join(f.dl, name, "Pack")).ID
	}
	a, b := mk(1, "alice"), mk(2, "bob")
	f.remove(a)
	f.wantKept(cached)
	f.remove(b)
	f.wantGone(cached)
}

// With accounts on, <download root>/<name> looks like a user's folder, but a row
// placed there still needs its files.
func TestRemoveRefs_TorrentFolderDirectlyUnderTheRoot(t *testing.T) {
	for name, files := range map[string][]string{"same torrent": {"e1.mkv"}, "another torrent": {"e1.mkv", "b.nfo"}} {
		t.Run(name, func(t *testing.T) {
			f := newRemoveFixture(t)
			f.h.authStore = &auth.Store{}
			file := f.file("Show/e1.mkv")
			alias := f.symlink(f.dl, filepath.Join(filepath.Dir(f.dl), "alias")) // both names of the folder count
			f.row(downloads.Download{UserID: 2, InfoHash: f.torrent("Show", files...), FileIndex: whole, FilePath: filepath.Join(alias, "Show")})
			f.remove(f.row(downloads.Download{UserID: 1, InfoHash: f.torrent("Show", "e1.mkv"), FileIndex: whole, FilePath: filepath.Dir(file)}).ID)
			f.wantKept(file)
		})
	}
}

// The folder of the remaining row was missing when the tables were read.
func TestRemoveRefs_FolderThatAppearsLater(t *testing.T) {
	f := newRemoveFixture(t)
	f.h.authStore = &auth.Store{}
	dir := filepath.Join(f.dl, "Show")
	f.row(downloads.Download{UserID: 2, InfoHash: f.torrent("Show", "e1.mkv", "b.nfo"), FileIndex: whole, FilePath: dir})
	mine := f.row(downloads.Download{UserID: 1, InfoHash: f.torrent("Show", "e1.mkv"), FileIndex: whole, FilePath: dir})
	f.h.SetRemover(removerFunc(func(int, string) { f.file("Show/e1.mkv") }))
	f.remove(mine.ID)
	f.wantKept(filepath.Join(dir, "e1.mkv"))
}

// Files of one torrent downloaded one by one land flat, so two of them can have
// the same name in the folder.
func TestRemoveRefs_SiblingWithTheSameBaseName(t *testing.T) {
	f := newRemoveFixture(t)
	hash := f.torrent("Film", "Sample/film.mkv", "film.mkv", "x.mkv")
	dest := filepath.Join(f.dl, "alice", "Film")
	mine := func(index int) downloads.Download {
		return downloads.Download{UserID: 1, InfoHash: hash, FileIndex: index}
	}
	part := f.file("alice/Film/film.mkv.part")
	sample := f.unfinished(mine(0), downloads.StatusPaused, dest)
	main := f.unfinished(mine(1), downloads.StatusPaused, dest)
	f.remove(sample.ID)
	f.wantKept(part)

	// Neither does a sibling whose folder is not known yet lose it.
	f.exec(fmt.Sprintf(`UPDATE downloads SET completion_dest='', status='queued' WHERE id=%d`, main.ID))
	f.remove(f.unfinished(mine(0), downloads.StatusPaused, dest).ID)
	f.wantKept(part)
}

// ".part" can be the end of a file's real name.
func TestRemoveRefs_FileReallyNamedPart(t *testing.T) {
	f := newRemoveFixture(t)
	file := f.file("alice/Film/film.mkv.part")
	f.row(downloads.Download{UserID: 1, InfoHash: f.torrent("Film", "film.mkv.part"), FileIndex: whole, FilePath: filepath.Dir(file)})
	f.remove(f.row(downloads.Download{UserID: 1, InfoHash: f.torrent("Film", "film.mkv"), FileIndex: whole, FilePath: filepath.Dir(file)}).ID)
	f.wantKept(file)
}

// The unfinished form of a file another torrent has in the folder.
func TestRemoveRefs_PartOfAnotherTorrentsFile(t *testing.T) {
	f := newRemoveFixture(t)
	file := f.file("alice/Film/film.mkv.part")
	f.unfinished(downloads.Download{UserID: 2, InfoHash: f.torrent("Film", "film.mkv", "b.nfo"), FileIndex: whole}, downloads.StatusPaused, filepath.Dir(file))
	f.remove(f.unfinished(downloads.Download{UserID: 1, InfoHash: f.torrent("Film", "film.mkv"), FileIndex: whole}, downloads.StatusPaused, filepath.Dir(file)).ID)
	f.wantKept(file)
}

// A row's path counts even when what is there could not be identified when the
// rows were read.
func TestRemoveRefs_PathOfAFileThatAppearsLater(t *testing.T) {
	f := newRemoveFixture(t)
	path := filepath.Join(f.dl, "alice", "film.mkv")
	f.row(downloads.Download{UserID: 2, InfoHash: hashOf('b'), FileIndex: 0, FilePath: path})
	mine := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: path})
	f.h.SetRemover(removerFunc(func(int, string) { f.fileAt(path); f.fileAt(path + partSuffix) }))
	f.remove(mine.ID)
	f.wantKept(path, path+partSuffix)
}

// Another file took the path of a finished one: the size tells.
func TestRemoveRefs_FinishedFileOfAnotherSize(t *testing.T) {
	for name, d := range map[string]downloads.Download{
		"by metainfo":           {FileIndex: 0, FileSize: int64(len("foreign file"))},
		"by metainfo, one file": {FileIndex: downloads.FileIndexAuto},
		"by the row":            {FileIndex: 0, FileSize: 7},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRemoveFixture(t)
			d.UserID, d.InfoHash, d.FilePath = 1, hashOf('a'), f.file("alice/film.mkv")
			if name != "by the row" {
				d.InfoHash = f.torrent("film.mkv")
			}
			if err := os.WriteFile(d.FilePath, []byte("foreign file"), 0o600); err != nil {
				t.Fatal(err)
			}
			f.remove(f.row(d).ID)
			f.wantKept(d.FilePath)
		})
	}
}

// A publication not finished yet reads the file from this disk.
func TestRemoveRefs_FileBeingPublished(t *testing.T) {
	f := newRemoveFixture(t)
	hash := f.torrent("Film", "film.mkv", "b.nfo")
	film, nfo := f.file("alice/Film/film.mkv"), f.file("alice/Film/b.nfo")
	st, err := publicationintent.NewPostgresStore(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.Create(context.Background(), publicationintent.Intent{ID: "p", IdempotencyKey: "k", OwnerID: 1, SourceNodeID: "primary",
		SourcePath: "torrent/" + hash + "/0", AssetID: "torrent:" + hash + ":0", AssetVersion: hash, DestinationID: "d", TargetAccountID: "acc",
		ContentSize: 7, DigestAlgorithm: "sha256", ContentDigest: strings.Repeat("a", 64), EvidenceMode: publicationintent.EvidenceTorrentV1Pieces,
		Origin: &publicationintent.OriginIdentity{InfoHash: hash, Length: 7}}); err != nil {
		t.Fatal(err)
	}
	row := func() int {
		return f.row(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole, FilePath: filepath.Dir(film)}).ID
	}
	f.remove(row())
	f.wantGone(nfo)
	f.wantKept(film)

	f.remove(f.row(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: downloads.FileIndexAuto, FilePath: film}).ID)
	f.wantKept(film)

	f.exec(`UPDATE publication_intents SET state='remote_created', remote_account_id='acc', remote_object_id='r'`)
	f.remove(row())
	f.wantKept(film)

	f.exec(`ALTER TABLE publication_intents RENAME TO publication_intents_away`)
	f.remove(row())
	f.exec(`ALTER TABLE publication_intents_away RENAME TO publication_intents`)
	f.wantKept(film)

	f.exec(`UPDATE publication_intents SET state='failed', failure='cancelled'`)
	f.remove(row())
	f.wantGone(film)
}

// Hidden names at the top of the cache are the streamer's own.
func TestRemoveRefs_TorrentNamedAfterTheStreamersState(t *testing.T) {
	f := newRemoveFixture(t)
	state := f.fileAt(filepath.Join(f.data, ".metainfo", "x.torrent"))
	f.remove(f.unfinished(downloads.Download{UserID: 1, InfoHash: f.torrent(".metainfo", "x.torrent"), FileIndex: whole}, downloads.StatusPaused, filepath.Join(f.dl, "x")).ID)
	f.wantKept(state)
}

// A cache linked into the download root is reached through its own root, not
// through the link.
func TestRemoveRefs_InnermostRootDecides(t *testing.T) {
	for _, outer := range []string{"download root", "cache"} {
		t.Run(outer, func(t *testing.T) {
			f := newRemoveFixture(t)
			inner, alias := f.data, filepath.Join(f.dl, "alias")
			f.h.dataDir = alias
			if outer == "cache" {
				inner, alias = f.dl, filepath.Join(f.data, "alias")
				f.h.dataDir, f.h.downloadDir = f.data, alias
			}
			f.symlink(inner, alias)
			file := f.fileAt(filepath.Join(inner, "film.mkv"))
			f.remove(f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: filepath.Join(alias, "film.mkv")}).ID)
			f.wantGone(file)
		})
	}
}

// The folder of a finished file is a link to another user's, inside the root.
func TestRemoveRefs_SymlinkedParentInsideTheRoot(t *testing.T) {
	f := newRemoveFixture(t)
	theirs := f.file("bob/film.mkv")
	f.symlink("bob", filepath.Join(f.dl, "alice"))
	f.remove(f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: filepath.Join(f.dl, "alice/film.mkv")}).ID)
	f.wantKept(theirs)
}

// The log names the row that keeps a file.
func TestRemoveRefs_LogNamesTheBlockingRow(t *testing.T) {
	f := newRemoveFixture(t)
	hash := f.torrent("Pack", "e1.mkv")
	file := f.file("alice/Pack/e1.mkv")
	mine := func() int {
		return f.row(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole, FilePath: filepath.Dir(file)}).ID
	}
	var out bytes.Buffer
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	for name, block := range map[string]func() *downloads.Download{
		"file": func() *downloads.Download {
			return f.row(downloads.Download{UserID: 2, InfoHash: hashOf('b'), FilePath: file})
		},
		"folder": func() *downloads.Download {
			return f.row(downloads.Download{UserID: 2, InfoHash: hash, FileIndex: whole, FilePath: filepath.Dir(file)})
		},
		"unfinished": func() *downloads.Download {
			return f.unfinished(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: 0}, downloads.StatusPaused, "")
		},
	} {
		out.Reset()
		blocker := block()
		f.remove(mine())
		if want := fmt.Sprintf("another download uses these files: download %d", blocker.ID); !strings.Contains(out.String(), want) {
			t.Errorf("%s: log lacks %q:\n%s", name, want, out.String())
		}
		f.deleteRow(blocker)
	}
}

// A symlink swapped in after the check must not lead to a file beside it, though
// os.Root follows links inside the root.
func TestUnlink_FolderSwappedForASymlink(t *testing.T) {
	f := newRemoveFixture(t)
	mine, victim := f.file("alice/Film/film.mkv"), f.file("bob/film.mkv")
	checked, err := os.Lstat(mine)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Dir(mine), filepath.Join(f.dl, "aside")); err != nil {
		t.Fatal(err)
	}
	f.symlink("../bob", filepath.Dir(mine))
	root, err := os.OpenRoot(f.dl)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err := unlink(root, "alice/Film/film.mkv", checked); !errors.Is(err, errReplaced) {
		t.Errorf("unlink = %v, want %v", err, errReplaced)
	}
	f.wantKept(victim)
	if err := unlink(root, "alice/Film/gone.mkv", checked); !os.IsNotExist(err) {
		t.Errorf("unlink of a missing file = %v", err)
	}
	if err := unlink(root, "nowhere/film.mkv", checked); !os.IsNotExist(err) {
		t.Errorf("unlink in a missing folder = %v", err)
	}
}
