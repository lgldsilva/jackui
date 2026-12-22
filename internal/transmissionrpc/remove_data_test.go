package transmissionrpc

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

const whole = downloads.FileIndexWholeTorrent

// Rows that do name a torrent's own data: it is deleted.
func TestRemoveData_DeletesOwnData(t *testing.T) {
	f := newRemoveFixture(t)
	single := f.file("alice/film.mkv")
	pack := filepath.Dir(f.file("alice/Movies/Pack/e1.mkv"))
	f.file("alice/Movies/Pack/sub/e2.mkv")
	frozen := filepath.Dir(f.file("alice/Movies/Old name/e1.mkv"))
	cached := filepath.Dir(f.fileAt(filepath.Join(f.data, "Cached", "e1.mkv")))

	a := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: single, Name: "film"})
	b := f.row(downloads.Download{UserID: 1, InfoHash: f.torrent("Pack", "e1.mkv", "sub/e2.mkv"), FileIndex: whole, FilePath: pack, Name: "Pack", Category: "Movies"})
	c := f.row(downloads.Download{UserID: 1, InfoHash: f.torrent("New name", "e1.mkv"), FileIndex: whole, FilePath: frozen, Name: "New name"})
	if err := f.st.SetCompletionDest(context.Background(), 1, c.ID, frozen); err != nil {
		t.Fatal(err)
	}
	d := f.row(downloads.Download{UserID: 1, InfoHash: f.torrent("Cached", "e1.mkv"), FileIndex: whole, FilePath: cached, Name: "Cached"})
	missing := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('e'), FileIndex: 0, FilePath: filepath.Join(f.dl, "nowhere", "gone.mkv")})

	f.remove(a.ID, b.ID, c.ID, d.ID, missing.ID)
	f.wantGone(single, pack, frozen, cached)
	f.wantKept(f.dl, f.data, filepath.Join(f.dl, "alice", "Movies"))
}

// Paths that are not provably the torrent's own data: the row goes, the disk
// stays.
func TestRemoveData_RefusesContainersAndForeignPaths(t *testing.T) {
	cases := map[string]func(f *removeFixture) downloads.Download{
		"download root": func(f *removeFixture) downloads.Download {
			return downloads.Download{FileIndex: whole, FilePath: f.dl, Name: "dl"}
		},
		"cache root": func(f *removeFixture) downloads.Download {
			return downloads.Download{FileIndex: whole, FilePath: f.data, Name: "cache"}
		},
		"ancestor of the roots": func(f *removeFixture) downloads.Download {
			return downloads.Download{FileIndex: whole, FilePath: filepath.Dir(f.dl), Name: filepath.Base(filepath.Dir(f.dl))}
		},
		"user folder": func(f *removeFixture) downloads.Download {
			return downloads.Download{FileIndex: whole, FilePath: filepath.Join(f.dl, "alice"), Name: "Pack"}
		},
		"category folder of another name": func(f *removeFixture) downloads.Download {
			return downloads.Download{FileIndex: whole, FilePath: filepath.Join(f.dl, "alice", "Movies"), Name: "Pack"}
		},
		"category folder the torrent is named after": func(f *removeFixture) downloads.Download {
			return downloads.Download{FileIndex: whole, FilePath: filepath.Join(f.dl, "alice", "Movies"), Name: "Movies", Category: "Movies/HD"}
		},
		"picked destination folder": func(f *removeFixture) downloads.Download {
			return downloads.Download{FileIndex: whole, FilePath: filepath.Join(f.dl, "alice", "Movies"), Name: "Movies",
				DestBase: filepath.Join(f.dl, "alice"), DestSubdir: "Movies"}
		},
		"directory of a one-file row": func(f *removeFixture) downloads.Download {
			return downloads.Download{FileIndex: 0, FilePath: filepath.Join(f.dl, "alice", "Movies", "Pack"), Name: "Pack"}
		},
		"relative path": func(*removeFixture) downloads.Download {
			return downloads.Download{FileIndex: 0, FilePath: "remove_data_test.go", Name: "x"}
		},
		"outside the roots": func(f *removeFixture) downloads.Download {
			return downloads.Download{FileIndex: 0, FilePath: f.fileAt(filepath.Join(f.shared, "promoted.mkv")), Name: "x"}
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			f := newRemoveFixture(t)
			keep := f.file("alice/Movies/Pack/e1.mkv")
			d := build(f)
			d.UserID, d.InfoHash = 1, f.torrent("Pack", "e2.mkv", "e3.mkv")
			f.remove(f.row(d).ID)
			f.wantKept(keep, f.data, f.shared, "remove_data_test.go")
			if filepath.IsAbs(d.FilePath) {
				f.wantKept(d.FilePath)
			}
		})
	}
}

// With accounts on, <download root>/<name> is a user's folder whatever the
// torrent is called.
func TestRemoveData_RefusesUserFolderWithAuthOn(t *testing.T) {
	f := newRemoveFixture(t)
	f.h.authStore = &auth.Store{}
	keep := f.file("alice/film.mkv")
	d := f.row(downloads.Download{UserID: 1, InfoHash: f.torrent("alice", "own.mkv"), FileIndex: whole, FilePath: filepath.Join(f.dl, "alice"), Name: "alice"})
	f.remove(d.ID)
	f.wantKept(keep)

	// Not even once it is empty.
	own := f.file("bob/own.mkv")
	f.remove(f.row(downloads.Download{UserID: 1, InfoHash: f.torrent("bob", "own.mkv"), FileIndex: whole, FilePath: filepath.Dir(own), Name: "bob"}).ID)
	f.wantGone(own)
	f.wantKept(filepath.Dir(own))
}

// A shared root nested in the download root stays, as does what was promoted
// into it.
func TestRemoveData_RefusesNestedSharedRoot(t *testing.T) {
	f := newRemoveFixture(t)
	f.h.sharedDir = filepath.Join(f.dl, "library")
	promoted := f.file("library/tv/ep.mkv")
	a := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: promoted, Name: "ep"})
	b := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('b'), FileIndex: whole, FilePath: f.h.sharedDir, Name: "library"})
	f.remove(a.ID, b.ID)
	f.wantKept(promoted)
}

func TestRemoveData_RefusesSymlinks(t *testing.T) {
	f := newRemoveFixture(t)
	outside := t.TempDir()
	target := f.fileAt(filepath.Join(outside, "Pack", "e1.mkv"))
	inside := f.file("alice/real/film.mkv")
	link := func(to, at string) string {
		if err := os.Symlink(to, at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	out := link(outside, filepath.Join(f.dl, "out"))
	in := link(filepath.Dir(inside), filepath.Join(f.dl, "alice", "alias"))
	leaf := link(target, filepath.Join(f.dl, "leaf.mkv"))

	f.remove(
		f.row(downloads.Download{UserID: 1, InfoHash: f.torrent("Pack", "e1.mkv"), FileIndex: whole, FilePath: filepath.Join(out, "Pack"), Name: "Pack"}).ID,
		f.row(downloads.Download{UserID: 1, InfoHash: hashOf('b'), FileIndex: 0, FilePath: filepath.Join(in, "film.mkv")}).ID,
		f.row(downloads.Download{UserID: 1, InfoHash: hashOf('c'), FileIndex: 0, FilePath: leaf}).ID,
	)
	f.wantKept(target, inside, leaf)
}

// The configured root may itself be a symlink; that is not an escape.
func TestRemoveData_RootBehindSymlink(t *testing.T) {
	f := newRemoveFixture(t)
	alias := filepath.Join(filepath.Dir(f.dl), "alias")
	if err := os.Symlink(f.dl, alias); err != nil {
		t.Fatal(err)
	}
	f.h.downloadDir = alias
	file := f.file("alice/film.mkv")
	f.remove(f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: filepath.Join(alias, "alice", "film.mkv")}).ID)
	f.wantGone(file)
}

// Rows whose files are not this download's to delete.
func TestRemoveData_KeepsSpecialRows(t *testing.T) {
	f := newRemoveFixture(t)
	ctx := context.Background()
	linkedFile, seedFile, archivedFile := f.file("a/linked.mkv"), f.file("a/drive.mkv"), f.file("a/archived.mkv")
	base := downloads.Download{UserID: 1, Magnet: "magnet:?xt=urn:btih:x", Name: "n"}

	l := base
	l.InfoHash = hashOf('a')
	linked, err := f.st.CreateLinked(ctx, l, linkedFile, 7)
	if err != nil {
		t.Fatal(err)
	}
	s := base
	s.InfoHash, s.FilePath = hashOf('b'), seedFile
	seed, err := f.st.CreateSeedingFromFile(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	arch := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('c'), FileIndex: 0, FilePath: archivedFile})
	if _, err := f.st.SetArchivedScoped(ctx, 1, arch.ID, false, true); err != nil {
		t.Fatal(err)
	}
	f.remove(linked.ID, seed.ID, arch.ID)
	f.wantKept(linkedFile, seedFile, archivedFile)
}

// Neither a file under a Drive seed path nor a folder holding one is touched,
// whatever row names it.
func TestRemoveData_NeverTouchesDriveSeedPaths(t *testing.T) {
	f := newRemoveFixture(t)
	published := f.file("alice/Pack/drive/film.mkv")
	boundedfs.DriveMounts.SetRoots([]string{filepath.Dir(published)})
	t.Cleanup(func() { boundedfs.DriveMounts.SetRoots(nil) })
	f.remove(
		f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: published}).ID,
		f.row(downloads.Download{UserID: 1, InfoHash: f.torrent("Pack", "drive/film.mkv"), FileIndex: whole, FilePath: filepath.Join(f.dl, "alice", "Pack"), Name: "Pack"}).ID,
	)
	f.wantKept(published)
}

// The seed path is known by its real name, the row by the configured root's.
func TestRemoveData_DriveSeedPathBehindTheRootsAlias(t *testing.T) {
	f := newRemoveFixture(t)
	published := f.file("alice/drive/film.mkv")
	boundedfs.DriveMounts.SetRoots([]string{filepath.Dir(published)})
	t.Cleanup(func() { boundedfs.DriveMounts.SetRoots(nil) })
	f.h.downloadDir = f.symlink(f.dl, filepath.Join(filepath.Dir(f.dl), "alias"))
	f.remove(f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: filepath.Join(f.h.downloadDir, "alice", "drive", "film.mkv")}).ID)
	f.wantKept(published)
}

// A row the worker never placed still carries the path its client sent, which
// may name anybody's file.
func TestRemoveData_IgnoresClientSuppliedPath(t *testing.T) {
	f := newRemoveFixture(t)
	ctx := context.Background()
	foreign, own := f.file("bob/private.mkv"), f.file("alice/Film/film.mkv")
	mk := func(hash, path string) *downloads.Download {
		d, err := f.st.Create(ctx, downloads.Download{UserID: 1, InfoHash: hash, FileIndex: 0, FilePath: path, Magnet: "magnet:?xt=urn:btih:" + hash})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	queued, running := mk(hashOf('a'), foreign), mk(f.torrent("film.mkv"), own)
	if err := f.st.SetCompletionDest(ctx, 1, running.ID, filepath.Dir(own)); err != nil {
		t.Fatal(err)
	}
	f.remove(queued.ID, running.ID)
	f.wantKept(foreign)
	f.wantGone(own)
}

// Data another remaining row uses stays, whatever the relation of the paths.
func TestRemoveData_KeptWhileAnotherRowNeedsIt(t *testing.T) {
	cases := map[string]func(f *removeFixture, pack string) downloads.Download{
		"same path": func(_ *removeFixture, pack string) downloads.Download {
			return downloads.Download{UserID: 2, InfoHash: hashOf('b'), FileIndex: whole, FilePath: pack}
		},
		"path inside": func(_ *removeFixture, pack string) downloads.Download {
			return downloads.Download{UserID: 2, InfoHash: hashOf('b'), FileIndex: 0, FilePath: filepath.Join(pack, "e1.mkv")}
		},
		"path containing": func(_ *removeFixture, pack string) downloads.Download {
			return downloads.Download{UserID: 2, InfoHash: hashOf('b'), FileIndex: whole, FilePath: filepath.Dir(pack)}
		},
		"same data behind a symlink": func(f *removeFixture, pack string) downloads.Download {
			alias := filepath.Join(f.dl, "alias")
			if err := os.Symlink(filepath.Dir(pack), alias); err != nil {
				f.t.Fatal(err)
			}
			return downloads.Download{UserID: 2, InfoHash: hashOf('b'), FileIndex: 0, FilePath: filepath.Join(alias, "Pack", "e1.mkv")}
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			f := newRemoveFixture(t)
			file := f.file("alice/Movies/Pack/e1.mkv")
			pack := filepath.Dir(file)
			mine := f.row(downloads.Download{UserID: 1, InfoHash: f.torrent("Pack", "e1.mkv"), FileIndex: whole, FilePath: pack, Name: "Pack"})
			other := f.row(build(f, pack))
			f.remove(mine.ID)
			f.wantKept(file)
			if !f.hasRow(other.ID) {
				t.Error("the other row was removed too")
			}
		})
	}
}

// A linked (dedup) row may reach the file through another mount of the same
// disk; a hard link stands in for that second name here.
func TestRemoveData_KeptWhileLinkedElsewhere(t *testing.T) {
	f := newRemoveFixture(t)
	file := f.file("alice/film.mkv")
	alias := filepath.Join(t.TempDir(), "film.mkv")
	if err := os.Link(file, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.CreateLinked(context.Background(), downloads.Download{UserID: 2, InfoHash: hashOf('b'), Magnet: "m"}, alias, 7); err != nil {
		t.Fatal(err)
	}
	f.remove(f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: file}).ID)
	f.wantKept(file)
}

// Removing every row of a torrent in one request deletes all of its files.
func TestRemoveData_LastRowOfTheRequestDeletes(t *testing.T) {
	f := newRemoveFixture(t)
	e1, e2 := f.file("alice/Pack/e1.mkv"), f.file("alice/Pack/e2.mkv")
	a := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: e1})
	b := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 1, FilePath: e2})
	c := f.row(downloads.Download{UserID: 2, InfoHash: hashOf('a'), FileIndex: 0, FilePath: e1})
	f.remove(a.ID, b.ID, c.ID)
	f.wantGone(e1, e2)
}

// The live torrent survives until no row of it is left.
func TestRemoveData_LiveTorrentStaysForOtherUser(t *testing.T) {
	f := newRemoveFixture(t)
	s := streamer.NewForTesting()
	hash, cleanup := s.SeedActiveForTesting("shared-torrent", time.Now().Add(-2*time.Hour))
	defer cleanup()
	f.h.streamer = s
	mine := f.row(downloads.Download{UserID: 1, InfoHash: hash.HexString(), FileIndex: whole})
	theirs := f.row(downloads.Download{UserID: 2, InfoHash: hash.HexString(), FileIndex: whole})

	f.remove(mine.ID)
	if n := len(s.ActiveList()); n != 1 {
		t.Fatalf("active torrents = %d, want 1: user 2 still has the row", n)
	}
	f.remove(theirs.ID)
	if n := len(s.ActiveList()); n != 0 {
		t.Fatalf("active torrents = %d, want 0 after the last row", n)
	}
}

// A library equal to, or around, the download root must not freeze every file.
func TestRemoveData_SharedRootHoldingDownloads(t *testing.T) {
	for _, up := range []bool{false, true} {
		f := newRemoveFixture(t)
		f.h.sharedDir = f.dl
		if up {
			f.h.sharedDir = filepath.Dir(f.dl)
		}
		file := f.file("alice/film.mkv")
		f.remove(f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: file}).ID)
		f.wantGone(file)
		f.wantKept(f.dl)
	}
}

// A remaining path that cannot be examined counts as a use of the data.
func TestRemoveData_KeptWhenUseIsUnknown(t *testing.T) {
	f := newRemoveFixture(t)
	file := f.file("alice/film.mkv")
	loop := filepath.Join(f.dl, "loop")
	f.row(downloads.Download{UserID: 2, InfoHash: hashOf('b'), FileIndex: 0, FilePath: f.symlink(loop, loop)})
	f.remove(f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: file}).ID)
	f.wantKept(file)
}

// A row that could not be deleted still protects its data, and the client is
// told.
func TestRemoveData_FailedRowKeepsTheData(t *testing.T) {
	pool := dbtest.NewDB(t)
	f := newRemoveFixture(t)
	e1, e2 := f.file("Pack/e1.mkv"), f.file("Pack/e2.mkv")
	a := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: e1})
	b := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 1, FilePath: e2})
	for _, q := range []string{
		`CREATE FUNCTION rpc_test_refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$`,
		fmt.Sprintf(`CREATE TRIGGER rpc_test_refuse BEFORE DELETE ON downloads FOR EACH ROW WHEN (OLD.id = %d) EXECUTE FUNCTION rpc_test_refuse()`, b.ID),
	} {
		if _, err := pool.ExecContext(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _, _ = pool.ExecContext(context.Background(), `DROP FUNCTION rpc_test_refuse CASCADE`) })

	resp := f.removeAs(sysIdent, []interface{}{float64(a.ID), float64(b.ID)})
	if !strings.Contains(resp.Result, "refused") {
		t.Errorf("result = %q, want the database error", resp.Result)
	}
	if f.hasRow(a.ID) || !f.hasRow(b.ID) {
		t.Error("want the first row gone and the second kept")
	}
	f.wantKept(e2)
}
