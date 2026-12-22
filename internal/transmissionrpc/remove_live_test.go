package transmissionrpc

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
)

// removerFunc is a DownloadRemover made of a function.
type removerFunc func(id int, infoHash string)

func (r removerFunc) Remove(id int, infoHash string) { r(id, infoHash) }

// The worker protects a running download from being dropped: its files go only
// once the worker let go of it.
func TestRemoveLive_RunningDownloadGoesThroughTheWorker(t *testing.T) {
	f := newRemoveFixture(t)
	hash := f.torrent("Pack", "e1.mkv")
	magnet := "magnet:?xt=urn:btih:" + hash
	ctx := context.Background()
	d, err := f.st.Create(ctx, downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole, Magnet: magnet})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetStatus(ctx, 1, d.ID, downloads.StatusDownloading); err != nil {
		t.Fatal(err)
	}
	// One tick only: a later one that listed the row before its removal would
	// start the torrent again behind the request.
	w := downloads.NewWorker(downloads.WorkerConfig{Store: f.st, Streamer: f.s, DataDir: f.data, DownloadDir: f.dl, Interval: time.Hour})
	w.Start()
	defer w.Stop()
	f.h.SetRemover(w)
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if got, err := f.st.Get(ctx, 1, d.ID); err == nil && got.CompletionDest != "" {
			break // placed, but maybe not tracked by the worker yet
		}
		if time.Now().After(deadline) {
			t.Fatal("the worker never started the download")
		}
	}
	part := f.fileAt(filepath.Join(f.data, "Pack", "e1.mkv.part"))

	f.remove(d.ID)
	if f.isActive(hash) || f.s.HoldsDownload("Pack") {
		t.Fatal("the torrent is still live or protected")
	}
	f.wantGone(part)
}

// An init that was starting when its row went holds the torrent a moment longer.
func TestRemoveLive_WaitsForAStartingDownload(t *testing.T) {
	f := newRemoveFixture(t)
	hash := f.torrent("Pack", "e1.mkv")
	f.start(hash)
	f.s.RegisterDownload("Pack")
	part := f.fileAt(filepath.Join(f.data, "Pack", "e1.mkv.part"))
	d := f.unfinished(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole}, downloads.StatusDownloading, filepath.Join(f.dl, "alice/Pack"))
	f.h.SetRemover(removerFunc(func(int, string) {
		time.AfterFunc(100*time.Millisecond, func() { f.s.UnregisterDownload("Pack") })
	}))
	f.remove(d.ID)
	f.wantGone(part)
}

// However many torrents refuse to go, the request waits once.
func TestRemoveLive_OneDeadlineForAllTorrents(t *testing.T) {
	f := newRemoveFixture(t)
	f.h.SetRemover(removerFunc(func(int, string) {}))
	var ids []int
	for _, name := range []string{"A", "B", "C"} {
		hash := f.torrent(name, "e1.mkv")
		f.start(hash)
		ids = append(ids, f.unfinished(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole}, downloads.StatusDownloading, filepath.Join(f.dl, name)).ID)
	}
	begin := time.Now()
	f.remove(ids...)
	if took := time.Since(begin); took < dropWait || took >= 2*dropWait {
		t.Errorf("took %v, want about %v in all", took, dropWait)
	}
}

// Without a worker to release it the torrent stays live, and so do its files.
func TestRemoveLive_FilesStayWhileTheTorrentIsLive(t *testing.T) {
	f := newRemoveFixture(t)
	hash := f.torrent("Pack", "e1.mkv")
	file := f.file("alice/Pack/e1.mkv")
	f.start(hash)
	d := f.unfinished(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole, Name: "Pack"}, downloads.StatusDownloading, filepath.Dir(file))
	f.remove(d.ID)
	f.wantKept(file)
}

// Somebody is watching: the files stay.
func TestRemoveLive_FinishedDownloadBeingWatched(t *testing.T) {
	f := newRemoveFixture(t)
	hash := f.torrent("Pack", "e1.mkv")
	file := f.file("alice/Pack/e1.mkv")
	f.start(hash)
	f.s.UnregisterDownload("Pack")
	f.s.AcquireViewer(metainfo.NewHashFromHex(hash))
	d := f.row(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole, FilePath: filepath.Dir(file), Name: "Pack"})
	f.remove(d.ID)
	f.wantKept(file)
}

// Nothing looks at the files again after the request: what is there later may be
// anybody's, the same release grabbed again and kept or another torrent's.
func TestRemoveLive_LaterFilesAreNeverTouched(t *testing.T) {
	f := newRemoveFixture(t)
	hash := f.torrent("Film", "film.mkv")
	dest := filepath.Join(f.dl, "alice", "Film")
	f.remove(f.unfinished(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole}, downloads.StatusMoving, dest).ID)
	film := f.file("alice/Film/film.mkv")
	regrab := f.row(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole, FilePath: dest})
	linked := f.linked(hashOf('b'), film)
	f.remove(regrab.ID) // in use: stays
	f.deleteRow(linked)
	other := f.unfinished(downloads.Download{UserID: 3, InfoHash: hash, FileIndex: 0}, downloads.StatusPaused, filepath.Join(f.dl, "carol", "Film"))
	f.remove(other.ID)
	f.wantKept(film)
}

// A live torrent reading another user's copy does not hold this one; one that
// reads this copy does.
func TestRemoveLive_SeedOfOneOfTwoCopies(t *testing.T) {
	f := newRemoveFixture(t)
	hash := f.torrent("Pack", "e1.mkv")
	mine, theirs, third := f.file("alice/Pack/e1.mkv"), f.file("bob/Pack/e1.mkv"), f.file("carol/Pack/e1.mkv")
	f.s.SetFilePathResolver(func(metainfo.Hash, int) (string, bool) { return theirs, true })
	f.start(hash)
	f.s.UnregisterDownload("Pack")
	row := func(user int, file string) int {
		return f.row(downloads.Download{UserID: user, InfoHash: hash, FileIndex: whole, FilePath: filepath.Dir(file), Name: "Pack"}).ID
	}
	a, b, c := row(1, mine), row(2, theirs), row(3, third)
	f.remove(a)
	f.wantGone(mine)
	f.remove(b)
	f.wantKept(theirs, third)
	if !f.isActive(hash) {
		t.Fatal("the torrent must stay for the row that is left")
	}
	f.remove(c)
	f.wantGone(third)
	f.wantKept(theirs)
}

// A row created while the request runs owns the files it is headed for.
func TestRemoveLive_RowsCreatedDuringTheRequest(t *testing.T) {
	ctx := context.Background()
	for name, claim := range map[string]func(f *removeFixture, hash, file string) downloads.Download{
		"same release grabbed again": func(_ *removeFixture, hash, _ string) downloads.Download {
			return downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole, Magnet: "m"}
		},
		"another torrent linked to the file": func(_ *removeFixture, _, file string) downloads.Download {
			return downloads.Download{UserID: 1, InfoHash: hashOf('b'), Magnet: "m", FilePath: file}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRemoveFixture(t)
			hash := f.torrent("Pack", "e1.mkv")
			file := f.file("alice/Pack/e1.mkv")
			d := f.row(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole, FilePath: filepath.Dir(file), Name: "Pack"})
			f.h.SetRemover(removerFunc(func(int, string) {
				if _, err := f.st.Create(ctx, claim(f, hash, file)); err != nil {
					t.Error(err)
				}
			}))
			resp := f.removeAs(sysIdent, []interface{}{float64(d.ID)})
			if resp.Result != "success" {
				t.Fatal(resp.Result)
			}
			f.wantKept(file)
		})
	}
}

// The database failing after the rows went keeps the files.
func TestRemoveLive_FilesStayWhenTheTableCannotBeRead(t *testing.T) {
	f := newRemoveFixture(t)
	file, moving := f.file("alice/film.mkv"), f.file("alice/Pack/e1.mkv")
	a := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: file})
	b := f.unfinished(downloads.Download{UserID: 1, InfoHash: f.torrent("Pack", "e1.mkv"), FileIndex: whole}, downloads.StatusPaused, filepath.Dir(moving))
	f.h.SetRemover(removerFunc(func(int, string) { _ = f.pool.Close() }))
	st, err := downloads.New(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	f.h.store = st
	if resp := f.removeAs(sysIdent, []interface{}{float64(a.ID), float64(b.ID)}); resp.Result != "success" {
		t.Fatal(resp.Result)
	}
	f.wantKept(file, moving)
}

// The renamer's own folder goes with its film; the folders it groups films in
// stay, and so does what only shares a name with the torrent's file.
func TestRemoveLive_RenamedFilmAndForeignSize(t *testing.T) {
	f := newRemoveFixture(t)
	film := f.file("alice/Filmes/Film (2020)/Film (2020).mkv")
	d := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: film, Name: "film.x265"})
	if err := f.st.SetCompletionDest(context.Background(), 1, d.ID, filepath.Join(f.dl, "alice", "film.x265")); err != nil {
		t.Fatal(err)
	}
	foreign := f.file("alice/Pack/e1.mkv")
	if err := os.WriteFile(foreign, []byte("somebody else's"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := f.row(downloads.Download{UserID: 1, InfoHash: f.torrent("Pack", "e1.mkv"), FileIndex: whole, FilePath: filepath.Dir(foreign)})
	f.remove(d.ID, p.ID)
	f.wantGone(filepath.Dir(film))
	f.wantKept(filepath.Join(f.dl, "alice", "Filmes"), foreign)
}

// Rows are looked at again while a big torrent is being deleted.
func TestRemoveLive_FileLinkedDuringALongDelete(t *testing.T) {
	f := newRemoveFixture(t)
	hash := f.torrent("Pack", "e1.mkv", "e2.mkv", "e3.mkv")
	e1, e2, e3 := f.file("alice/Pack/e1.mkv"), f.file("alice/Pack/e2.mkv"), f.file("alice/Pack/e3.mkv")
	d := f.row(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole, FilePath: filepath.Dir(e1)})
	clock := time.Now()
	f.h.now = func() time.Time {
		clock = clock.Add(recheckEvery)
		if _, err := os.Stat(e1); os.IsNotExist(err) && !f.hasRowAt(e3) {
			f.linked(hashOf('b'), e3)
		}
		return clock
	}
	f.remove(d.ID)
	f.wantGone(e1, e2)
	f.wantKept(e3)
}

// The piece cache names a torrent's folder after the torrent, so another active
// one of the same name may be reading the file.
func TestRemoveLive_CacheOfAnotherActiveTorrent(t *testing.T) {
	f := newRemoveFixture(t)
	mine, theirs := f.torrent("Film", "film.mkv"), f.torrent("Film", "film.mkv", "b.nfo")
	cached := f.fileAt(filepath.Join(f.data, "Film", "film.mkv"))
	part := f.fileAt(filepath.Join(f.data, "Film", "film.mkv.part"))
	f.start(theirs)
	f.s.UnregisterDownload("Film")
	f.remove(f.unfinished(downloads.Download{UserID: 1, InfoHash: mine, FileIndex: whole}, downloads.StatusPaused, filepath.Join(f.dl, "alice", "Film")).ID)
	if !f.isActive(theirs) {
		t.Fatal("the other torrent must stay active")
	}
	f.wantKept(cached, part)
}

// The row went through another route while the request was running: whoever
// removed it did not ask for its files to go.
func TestRemoveLive_RowRemovedByAnotherRoute(t *testing.T) {
	f := newRemoveFixture(t)
	file := f.file("alice/film.mkv")
	first := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0})
	second := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('b'), FileIndex: 0, FilePath: file})
	f.exec(`CREATE FUNCTION rpc_test_other() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN DELETE FROM downloads WHERE id = OLD.id + 1; RETURN OLD; END $$`,
		fmt.Sprintf(`CREATE TRIGGER rpc_test_other AFTER DELETE ON downloads FOR EACH ROW WHEN (OLD.id = %d) EXECUTE FUNCTION rpc_test_other()`, first.ID))
	t.Cleanup(func() { f.exec(`DROP FUNCTION rpc_test_other CASCADE`) })
	f.remove(first.ID, second.ID)
	f.wantKept(file)
}

// The database goes away after the first file: nothing more is deleted on what
// was known before.
func TestRemoveLive_DatabaseFailsMidLoop(t *testing.T) {
	f := newRemoveFixture(t)
	hash := f.torrent("Pack", "e1.mkv", "e2.mkv", "e3.mkv")
	e1, e2, e3 := f.file("alice/Pack/e1.mkv"), f.file("alice/Pack/e2.mkv"), f.file("alice/Pack/e3.mkv")
	d := f.row(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole, FilePath: filepath.Dir(e1)})
	st, err := downloads.New(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	f.h.store = st
	clock := time.Now()
	f.h.now = func() time.Time {
		if _, err := os.Stat(e1); os.IsNotExist(err) {
			_ = f.pool.Close()
		}
		clock = clock.Add(recheckEvery)
		return clock
	}
	if resp := f.removeAs(sysIdent, float64(d.ID)); resp.Result != "success" {
		t.Fatal(resp.Result)
	}
	f.wantGone(e1)
	f.wantKept(e2, e3)
}
