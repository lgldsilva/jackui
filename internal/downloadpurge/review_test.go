package downloadpurge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// promoted is an *arr download auto-promote put in the library.
func (f *fixture) promoted(user int) (*downloads.Download, string) {
	f.t.Helper()
	f.cfg.SharedDir, f.cfg.PerUser = filepath.Join(f.dl, "..", "shared"), true
	p := f.file("../shared/tv/Show/a.mkv")
	ctx := context.Background()
	d, err := f.st.Create(ctx, downloads.Download{UserID: user, InfoHash: f.film("a"), FilePath: p, Magnet: "m", Category: "tv", Source: downloads.SourceArr})
	f.must(err)
	f.must(f.st.SetCompletionDest(ctx, user, d.ID, filepath.Dir(p)))
	f.must(f.st.SetStatus(ctx, user, d.ID, downloads.StatusCompleted))
	return d, p
}

func (f *fixture) purgeAll() []Result {
	f.t.Helper()
	all, err := f.st.ListAllStrict(context.Background())
	f.must(err)
	p := New(f.cfg)
	removed, remaining, err := p.DeleteRows(all, func(downloads.Download) bool { return true })
	f.must(err)
	return p.Purge(removed, remaining)
}

// The library belongs to everybody: a user keeps it, an *arr replaces its own.
func TestLibrary_KeptFromTheWebDeletedOverRPC(t *testing.T) {
	f := newFixture(t)
	d, p := f.promoted(me)
	f.wantTorrents(f.removeWith(mounts{filepath.Dir(f.dl)}, d), Torrent{InfoHash: d.InfoHash, Kept: kept(ReasonPromoted, 1)})
	f.want(true, p)

	f.promoted(me)
	if res := f.purgeAll(); len(res) != 1 || res[0].Deleted != 1 {
		t.Errorf("over RPC: %+v", res)
	}
	f.want(false, filepath.Dir(p))
	f.want(true, filepath.Join(f.cfg.SharedDir, "tv"))
}

// The download folder is no exception to the caller's rule.
func TestRule_DecidesInTheDownloadFolder(t *testing.T) {
	f := newFixture(t)
	p := f.file("a/a.mkv")
	d := f.done(me, f.film("a"), 0, p)
	f.wantTorrents(f.removeWith(mounts{}, d), Torrent{InfoHash: d.InfoHash, Kept: kept(ReasonOutside, 1)})
	f.want(true, p)
}

// A row's path is not a way into the piece cache.
func TestRule_CacheOnlyThroughTheLayout(t *testing.T) {
	f := newFixture(t)
	p := f.file("../cache/Else/a.mkv")
	d := f.done(me, f.film("a"), 0, p)
	f.wantTorrents(f.removeWith(mounts{f.dl}, d), Torrent{InfoHash: d.InfoHash, Kept: kept(ReasonNotPlaced, 0)})
	f.want(true, p)
}

// A Drive folder is protected by every name that leads to it.
func TestDrive_RootThroughASymlink(t *testing.T) {
	for name, tc := range map[string]struct{ root, link, to string }{
		"the root is the link":    {root: "../seeds", link: "../seeds", to: "a"},
		"a folder above is":       {root: "../m/drive", link: "../m", to: "a"},
		"the download folder has": {root: "../real", link: "a", to: "../real"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			at := func(rel string) string { return filepath.Join(f.dl, rel) }
			f.must(os.MkdirAll(at(tc.to), 0o700))
			f.must(os.Symlink(at(tc.to), at(tc.link)))
			p := f.file("a/drive/a.mkv")
			boundedfs.DriveMounts.SetRoots([]string{at(tc.root)})
			t.Cleanup(func() { boundedfs.DriveMounts.SetRoots(nil) })
			d := f.done(me, f.film("a"), 0, p)
			f.wantTorrents(f.removeWith(mounts{f.dl}, d), Torrent{InfoHash: d.InfoHash, Kept: kept(ReasonDriveCopy, 1)})
			f.want(true, p)
		})
	}
}

// Name and size do not make a file the torrent's.
func TestContent_ReplacedByAFileOfTheSameSize(t *testing.T) {
	f := newFixture(t)
	p := f.file("a/Pack/e1.mkv")
	f.must(os.WriteFile(p, []byte("another"), 0o600))
	d := f.done(me, f.torrent("Pack", "e1.mkv"), whole, filepath.Dir(p))
	f.wantTorrents(f.removeWith(mounts{f.dl}, d), Torrent{InfoHash: d.InfoHash, Kept: kept("content_differs", 1)})
	f.want(true, p)
}

func TestContent_UnrelatedPartFile(t *testing.T) {
	f := newFixture(t)
	p, part := f.file("a/a.mkv"), f.file("a/a.mkv.part")
	f.must(os.WriteFile(part, []byte("somebody's own notes"), 0o600))
	d := f.done(me, f.film("a"), 0, p)
	f.wantTorrents(f.removeWith(mounts{f.dl}, d), Torrent{InfoHash: d.InfoHash, DeletedFiles: 1, Kept: []Kept{}})
	f.want(false, p)
	f.want(true, part)
}

// Two torrents of the same name share the cache: the one that stays is paused and
// has no folder yet.
func TestCache_SharedWithAnUnplacedTorrent(t *testing.T) {
	for _, user := range []int{me, other} {
		f := newFixture(t)
		p := f.file("../cache/Pack/film.mkv.part")
		h := f.torrent("Pack", "film.mkv")
		f.row(user, f.torrent("Pack", "film.mkv", "b.nfo"), whole, "", downloads.StatusPaused)
		d := f.row(me, h, whole, filepath.Join(f.data, "Pack"), downloads.StatusPaused)
		f.wantTorrents(f.removeWith(mounts{f.dl}, d), Torrent{InfoHash: h, Kept: kept(ReasonInUse, 1)})
		f.want(true, p)
	}
}

// during runs start in the background the first time the caller's rule is asked,
// which is after the uses of the file were read.
type during struct {
	mounts
	start func()
	began bool
	done  chan struct{}
}

func (d *during) RootOf(ctx context.Context, path string) (string, Place) {
	if !d.began {
		d.began, d.done = true, make(chan struct{})
		go func() { defer close(d.done); d.start() }()
		select {
		case <-d.done:
		case <-time.After(100 * time.Millisecond): // it waits for the removal
		}
	}
	return d.mounts.RootOf(ctx, path)
}

// Whoever starts to use a file while it is being removed either keeps it or finds
// it gone from the start: it never has it taken away.
func TestClaim_NobodyLosesAFileTheyFound(t *testing.T) {
	ctx := context.Background()
	for name, use := range map[string]func(f *fixture, tr *transfer.Tracker, p, hash string){
		"a move": func(_ *fixture, tr *transfer.Tracker, p, _ string) { tr.Hold(p) },
		"a stored move": func(f *fixture, _ *transfer.Tracker, p, _ string) {
			st, err := transfer.OpenStore(f.pool)
			if err == nil {
				_, err = st.Add(ctx, transfer.Pending{Kind: "promote", Src: p, Dst: "/x"})
			}
			if err != nil {
				f.t.Error(err)
			}
		},
		"a link": func(f *fixture, _ *transfer.Tracker, p, _ string) {
			if _, err := f.st.CreateLinked(ctx, downloads.Download{UserID: other, InfoHash: hash("b"), Magnet: "m"}, p, 7); err != nil {
				f.t.Error(err)
			}
		},
		"an add": func(f *fixture, _ *transfer.Tracker, _, hash string) {
			if _, err := f.st.Create(ctx, downloads.Download{UserID: me, InfoHash: hash, FileIndex: whole, Magnet: "m"}); err != nil {
				f.t.Error(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, tr := newFixture(t), transfer.New()
			f.cfg.Moves = tr
			p, h := f.file("../nas/a/a.mkv"), f.film("a")
			var found bool
			d := f.row(me, h, 0, filepath.Join(f.data, "a.mkv"), downloads.StatusPaused)
			f.must(f.st.SetCompletionDest(ctx, me, d.ID, filepath.Dir(p)))
			late := &during{mounts: mounts{filepath.Dir(filepath.Dir(p))}, start: func() {
				use(f, tr, p, h)
				_, err := os.Stat(p)
				found = err == nil
			}}
			f.removeWith(late, d)
			if late.done == nil {
				t.Fatal("the rule was never asked")
			}
			<-late.done
			if _, err := os.Stat(p); (err == nil) != found {
				t.Errorf("found when it started: %v, there at the end: %v", found, err == nil)
			}
		})
	}
}

// What changes while a removal waits for its turn counts.
func TestRows_SiblingArchivedMeanwhile(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	h := f.torrent("Pack", "e1.mkv", "e2.mkv")
	e1, e2 := f.file("a/Pack/e1.mkv"), f.file("a/Pack/e2.mkv")
	a, b := f.done(me, h, 0, e1), f.done(me, h, 1, e2)
	tx, err := f.pool.BeginTx(ctx, nil)
	f.must(err)
	_, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('downloads.queue', $1))`, me)
	f.must(err)
	done := make(chan Report)
	go func() { done <- f.removeWith(mounts{f.dl}, a) }()
	time.Sleep(200 * time.Millisecond)
	_, err = f.st.SetArchivedScoped(ctx, me, b.ID, false, true)
	f.must(err)
	f.must(tx.Commit())
	<-done
	f.want(false, e1)
	f.want(true, e2)
	if !f.hasRow(b) {
		t.Error("the archived sibling is gone")
	}
}

// The database finds no file for a row that never got one: that is told.
func TestUnresolved_IsTold(t *testing.T) {
	f := newFixture(t)
	d := f.unfinished(me, f.torrent("Pack", "e1.mkv", "e2.mkv"), downloads.FileIndexAuto, filepath.Join(f.dl, "a", "Pack"))
	f.wantTorrents(f.removeWith(mounts{f.dl}, d), Torrent{InfoHash: d.InfoHash, Kept: kept("unresolved", 0)})
}

// With accounts on, a row leads only into its owner's folder, whatever it says and
// also where no mount shows the download folder.
func TestRule_OwnFolderOnly(t *testing.T) {
	for name, tc := range map[string]struct {
		file string
		rule Rule
		gone bool
	}{
		"mine, no mount":           {"ana/a.mkv", nil, true},
		"mine, refused":            {"ana/a.mkv", mounts{}, false},
		"another user's, no mount": {"bia/a.mkv", nil, false},
		"another user's, allowed":  {"bia/a.mkv", mounts{"/"}, false},
		"nobody's":                 {"a.mkv", nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.cfg.PerUser = true
			p := f.file(tc.file)
			d := f.done(me, f.film("a"), 0, p)
			rep, err := New(f.cfg).RemoveOwned(Request{Owner: me, Folder: "ana", IDs: []int{d.ID}, Rule: tc.rule})
			f.must(err)
			f.want(!tc.gone, p)
			if !tc.gone {
				f.wantTorrents(rep, Torrent{InfoHash: d.InfoHash, Kept: kept(ReasonOutside, 1)})
			}
		})
	}
	r := dataRoots{downloads: dataRoot{"/dl", "/dl"}, perUser: "/dl"}
	for _, user := range []string{"", ".", "..", "a/b"} {
		if r.inFolderOf(user, "/dl/a/b/film.mkv") {
			t.Errorf("%q counts as a folder", user)
		}
	}
}

// The destinations stored in the database protect their folders before anything
// seeds from them.
func TestDrive_RootsFromTheDatabase(t *testing.T) {
	f := newFixture(t)
	p := f.file("a/drive/a.mkv")
	_, err := f.pool.ExecContext(context.Background(), `INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id, seed_path) VALUES ('a', 'l', 'f', $1)`, filepath.Dir(p))
	f.must(err)
	d := f.done(me, f.film("a"), 0, p)
	f.wantTorrents(f.remove(d), Torrent{InfoHash: d.InfoHash, Kept: kept(ReasonDriveCopy, 1)})
	f.want(true, p)
}

// A Drive folder nobody can examine could be anywhere.
func TestDrive_RootThatCannotBeResolved(t *testing.T) {
	f := newFixture(t)
	loop := filepath.Join(t.TempDir(), "loop")
	f.must(os.Symlink(loop, loop))
	boundedfs.DriveMounts.SetRoots([]string{loop})
	t.Cleanup(func() { boundedfs.DriveMounts.SetRoots(nil) })
	p := f.file("a/a.mkv")
	d := f.done(me, f.film("a"), 0, p)
	f.wantTorrents(f.remove(d), Torrent{InfoHash: d.InfoHash, Kept: kept(ReasonDriveBlind, 1)})
	f.want(true, p)
}

// Two names of one folder that no symlink tells of, as a bind mount gives.
func TestDrive_SameFolderByAnotherName(t *testing.T) {
	same := fileID{1, 2}
	d := driveRoots{roots: []driveRoot{{dataRoot{"/mnt/drive", "/mnt/drive"}, same}}, folder: func(dir string) (fileID, error) {
		if dir == "/dl/x" {
			return same, nil
		}
		return fileID{1, uint64(len(dir)) + 10}, nil
	}}
	if err := d.holds("/dl/x/a.mkv", "/dl/x/a.mkv"); !errors.Is(err, errDrivePath) {
		t.Errorf("err = %v", err)
	}
	if err := d.holds("/dl/y/a.mkv", "/dl/y/a.mkv"); err != nil {
		t.Errorf("another folder: %v", err)
	}
}

// Without its metainfo, a row that stays holds everything under its torrent's name.
func TestCache_TorrentWithoutMetainfo(t *testing.T) {
	f, ctx := newFixture(t), context.Background()
	p, h := f.file("../cache/Pack/e1.mkv"), f.torrent("Pack", "e1.mkv")
	theirs := f.row(other, hash("b"), whole, "", downloads.StatusPaused)
	f.must(f.st.UpdateName(ctx, other, theirs.ID, "Pack"))
	f.wantTorrents(f.remove(f.row(me, h, whole, p, downloads.StatusPaused)), Torrent{InfoHash: h, Kept: kept(ReasonInUse, 1)})
	f.want(true, p)
	f.must(f.st.UpdateName(ctx, other, theirs.ID, "Another"))
	f.wantTorrents(f.remove(f.row(me, h, whole, p, downloads.StatusPaused)), Torrent{InfoHash: h, DeletedFiles: 1, Kept: []Kept{}})
}

// later runs do on the second question about a file: it was examined by then.
type later struct {
	mounts
	asked int
	do    func()
}

func (l *later) RootOf(ctx context.Context, path string) (string, Place) {
	if l.asked++; l.asked == 2 {
		l.do()
	}
	return l.mounts.RootOf(ctx, path)
}

func TestReplaced_AfterItWasExamined(t *testing.T) {
	f := newFixture(t)
	p := f.file("a/a.mkv")
	d := f.done(me, f.film("a"), 0, p)
	rep := f.removeWith(&later{mounts: mounts{f.dl}, do: func() {
		f.must(os.WriteFile(p+"~", []byte("another"), 0o600))
		f.must(os.Rename(p+"~", p))
	}}, d)
	f.wantTorrents(rep, Torrent{InfoHash: d.InfoHash, Kept: kept(ReasonOtherFile, 1)})
	f.want(true, p)
}

func TestRemoveOwned_SelectionAndStop(t *testing.T) {
	f := newFixture(t)
	p := f.file("a/a.mkv")
	d := f.done(me, f.film("a"), 0, p)
	stop := make(chan struct{})
	close(stop)
	req := Request{Owner: me, IDs: []int{d.ID}, Selection: "another", Stop: stop}
	if _, err := New(f.cfg).RemoveOwned(req); !errors.Is(err, ErrSelectionChanged) || !f.hasRow(d) {
		t.Errorf("err = %v, row there = %v", err, f.hasRow(d))
	}
	req.Selection = downloads.SelectionOf([]downloads.Download{*d})
	rep, err := New(f.cfg).RemoveOwned(req)
	f.must(err)
	f.wantTorrents(rep, Torrent{InfoHash: d.InfoHash, Kept: kept(ReasonStopped, 1)})
	f.want(true, p)
}

// A rule that does not answer is not asked again, by anybody.
func TestRuled_StuckRule(t *testing.T) {
	f := newFixture(t)
	refs := New(f.cfg).newDataRefs(nil)
	refs.ofUser, refs.stuck, refs.rule = true, true, &later{do: func() { t.Error("asked") }, asked: 1}
	if _, err := refs.ruled(filepath.Join(f.dl, "a.mkv"), true); !errors.Is(err, errOffline) {
		t.Errorf("err = %v", err)
	}
}

// The library and the cache are what they are by any name, also one no symlink
// tells of.
func TestProtected_ByRealPathAndFolder(t *testing.T) {
	f := newFixture(t)
	library, cached := f.file("../library/a.mkv"), f.file("../cache/a.mkv")
	f.cfg.SharedDir = filepath.Dir(library)
	refs := New(f.cfg).newDataRefs(nil)
	refs.ofUser = true
	refs.dirs = map[string]fileID{}
	real := func(p string) string { p, err := filepath.EvalSymlinks(p); f.must(err); return p }
	for path, want := range map[string]error{real(library): errPromoted, real(cached): errOutsideRoots, real(f.file("a.mkv")): nil} {
		if err := refs.protected(dataFile{}, path); !errors.Is(err, want) || (err == nil) != (want == nil) {
			t.Errorf("%s: %v, want %v", path, err, want)
		}
	}
	// As a bind mount of the library in the download folder answers.
	mine := real(f.file("bound/a.mkv"))
	info, err := os.Stat(filepath.Dir(library))
	f.must(err)
	refs.dirs[filepath.Dir(mine)] = idOf(info)
	if err := refs.protected(dataFile{}, mine); !errors.Is(err, errPromoted) {
		t.Errorf("the library under another name: %v", err)
	}
	f.must(os.RemoveAll(filepath.Dir(library)))
	if err := refs.protected(dataFile{}, mine); err != nil {
		t.Errorf("no library there: %v", err)
	}
}

// Nothing can be claimed: every file stays.
func TestClaim_Refused(t *testing.T) {
	f := newFixture(t)
	p := f.file("a/a.mkv")
	d := f.done(me, f.film("a"), 0, p)
	refs := New(f.cfg).newDataRefs(nil)
	info, err := os.Lstat(p)
	f.must(err)
	res := &Result{Row: *d}
	_ = f.pool.Close()
	refs.p.take([]item{{res: res, f: dataFile{path: p, size: 7}, info: info}}, refs)
	if res.Deleted != 0 || !reflect.DeepEqual(res.Kept, kept(ReasonFailed, 1)) {
		t.Errorf("result = %+v", res)
	}
	f.want(true, p)
}

// A disk that goes away between the check and the deletion, leaving its empty
// mount point: the files are on it still, and the answer must say they stayed.
func TestOffline_AfterItWasExamined(t *testing.T) {
	f := newFixture(t)
	p := f.file("../nas/Pack/e1.mkv")
	nas := filepath.Dir(filepath.Dir(p))
	d := f.picked(me, f.torrent("Pack", "e1.mkv"), whole, filepath.Dir(p), downloads.StatusCompleted)
	rep := f.removeWith(&later{mounts: mounts{nas}, do: func() {
		f.must(os.Rename(nas, nas+"-away"))
		f.must(os.Mkdir(nas, 0o700))
	}}, d)
	f.wantTorrents(rep, Torrent{InfoHash: d.InfoHash, Kept: kept(ReasonOffline, 1)})
	f.want(true, filepath.Join(nas+"-away", "Pack", "e1.mkv"))
}
