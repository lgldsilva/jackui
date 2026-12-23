package downloadpurge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/downloads"
)

// mounts lets the caller delete below these folders.
type mounts []string

func (m mounts) Refresh(context.Context) bool { return true }

func (m mounts) RootOf(_ context.Context, path string) (string, Place) {
	for _, root := range m {
		if within(path, root) && path != root {
			return root, Allowed
		}
	}
	return "", Denied
}

// picked is a finished download of a pack into a folder the user chose.
func (f *fixture) picked(user int, hash string, index int, dest string, status string) *downloads.Download {
	f.t.Helper()
	d := f.row(user, hash, index, filepath.Join(f.data, "Pack"), status)
	f.must(f.st.SetCompletionDest(context.Background(), user, d.ID, dest))
	if status == downloads.StatusCompleted {
		f.must(f.st.SetFilePath(context.Background(), user, d.ID, dest))
	}
	return d
}

func (f *fixture) removeWith(m Rule, rows ...*downloads.Download) Report {
	f.t.Helper()
	req := Request{Owner: rows[0].UserID, Rule: m, Folder: "me"}
	for _, d := range rows {
		req.IDs = append(req.IDs, d.ID)
	}
	rep, err := New(f.cfg).RemoveOwned(req)
	f.must(err)
	return rep
}

func TestRemoveOwned_DestinationInAMount(t *testing.T) {
	done := downloads.StatusCompleted
	for name, tc := range map[string]struct {
		// set returns the row, the mounts the caller may delete from, and files that stay.
		set  func(f *fixture, h, nas string) (*downloads.Download, Rule, []string)
		want Torrent
	}{
		"allowed": {func(f *fixture, h, nas string) (*downloads.Download, Rule, []string) {
			f.file("../nas/films/Pack/e1.mkv")
			keep := f.file("../nas/films/other.mkv")
			return f.picked(me, h, whole, filepath.Join(nas, "films", "Pack"), done), mounts{nas}, []string{keep}
		}, Torrent{DeletedFiles: 1, Kept: []Kept{}}},
		"not allowed": {func(f *fixture, h, nas string) (*downloads.Download, Rule, []string) {
			p := f.file("../nas/Pack/e1.mkv")
			return f.picked(me, h, whole, filepath.Dir(p), done), mounts{}, []string{p}
		}, Torrent{Kept: kept(ReasonOutside, 1)}},
		"no rule for this caller": {func(f *fixture, h, nas string) (*downloads.Download, Rule, []string) {
			p := f.file("../nas/Pack/e1.mkv")
			return f.picked(me, h, whole, filepath.Dir(p), done), nil, []string{p}
		}, Torrent{Kept: kept(ReasonOutside, 1)}},
		"moved there since": {func(f *fixture, h, nas string) (*downloads.Download, Rule, []string) {
			p := f.file("../nas/Pack/e1.mkv")
			d := f.picked(me, h, whole, filepath.Dir(p), done)
			f.must(f.st.SetCompletionDest(context.Background(), me, d.ID, filepath.Join(f.dl, "a", "Pack")))
			return d, mounts{nas}, []string{p}
		}, Torrent{Kept: kept(ReasonOutside, 1)}},
		"in the shared library": {func(f *fixture, h, nas string) (*downloads.Download, Rule, []string) {
			p := f.file("../nas/library/Pack/e1.mkv")
			f.cfg.SharedDir = filepath.Join(nas, "library")
			return f.picked(me, h, whole, filepath.Dir(p), done), mounts{nas}, []string{p}
		}, Torrent{Kept: kept(ReasonPromoted, 1)}},
		"in the shared library under another name": {func(f *fixture, h, nas string) (*downloads.Download, Rule, []string) {
			p := f.file("../nas/library/Pack/e1.mkv")
			f.cfg.SharedDir = filepath.Join(filepath.Dir(nas), "shared")
			f.must(os.Symlink(filepath.Join(nas, "library"), f.cfg.SharedDir))
			return f.picked(me, h, whole, filepath.Dir(p), done), mounts{nas}, []string{p}
		}, Torrent{Kept: kept(ReasonPromoted, 1)}},
		"seeds a Drive publication": {func(f *fixture, h, nas string) (*downloads.Download, Rule, []string) {
			p := f.file("../nas/drive/Pack/e1.mkv")
			boundedfs.DriveMounts.SetRoots([]string{filepath.Join(nas, "drive")})
			f.t.Cleanup(func() { boundedfs.DriveMounts.SetRoots(nil) })
			return f.picked(me, h, whole, filepath.Dir(p), done), mounts{nas}, []string{p}
		}, Torrent{Kept: kept(ReasonDriveCopy, 1)}},
		"a folder that is a symlink": {func(f *fixture, h, nas string) (*downloads.Download, Rule, []string) {
			p := f.file("../nas/private/e1.mkv")
			f.must(os.Symlink(filepath.Dir(p), filepath.Join(nas, "Pack")))
			return f.picked(me, h, whole, filepath.Join(nas, "Pack"), done), mounts{nas}, []string{p}
		}, Torrent{Kept: kept(ReasonSymlink, 1)}},
		"a file that is a symlink": {func(f *fixture, h, nas string) (*downloads.Download, Rule, []string) {
			p, link := f.file("../elsewhere/e1.mkv"), filepath.Join(nas, "Pack", "e1.mkv")
			f.must(os.Mkdir(filepath.Dir(link), 0o700))
			f.must(os.Symlink(p, link))
			return f.picked(me, h, whole, filepath.Dir(link), done), mounts{nas}, []string{p, link}
		}, Torrent{Kept: kept(ReasonSymlink, 1)}},
		"offline, its folder empty": {func(f *fixture, h, nas string) (*downloads.Download, Rule, []string) {
			return f.picked(me, h, whole, filepath.Join(nas, "Pack"), done), mounts{nas}, nil
		}, Torrent{Kept: kept(ReasonOffline, 1)}},
		"offline, its folder gone": {func(f *fixture, h, nas string) (*downloads.Download, Rule, []string) {
			f.must(os.Remove(nas))
			return f.picked(me, h, whole, filepath.Join(nas, "Pack"), done), mounts{nas}, nil
		}, Torrent{Kept: kept(ReasonOffline, 1)}},
		"already deleted there": {func(f *fixture, h, nas string) (*downloads.Download, Rule, []string) {
			keep := f.file("../nas/other.mkv")
			return f.picked(me, h, whole, filepath.Join(nas, "Pack"), done), mounts{nas}, []string{keep}
		}, Torrent{Kept: []Kept{}}},
		"read-only": {func(f *fixture, h, nas string) (*downloads.Download, Rule, []string) {
			if os.Geteuid() == 0 {
				f.t.Skip("root ignores folder permissions")
			}
			p := f.file("../nas/Pack/e1.mkv")
			f.must(os.Chmod(filepath.Dir(p), 0o500))                     //nolint:gosec // read-only on purpose
			f.t.Cleanup(func() { _ = os.Chmod(filepath.Dir(p), 0o700) }) //nolint:gosec // test folder
			return f.picked(me, h, whole, filepath.Dir(p), done), mounts{nas}, []string{p}
		}, Torrent{Kept: kept(ReasonReadOnly, 1)}},
		"partly in the cache": {func(f *fixture, h, nas string) (*downloads.Download, Rule, []string) {
			f.file("../nas/Pack/e1.mkv.part")
			f.file("../cache/Pack/e1.mkv")
			return f.picked(me, h, whole, filepath.Join(nas, "Pack"), downloads.StatusPaused), mounts{nas}, nil
		}, Torrent{DeletedFiles: 2, Kept: []Kept{}}},
		"partly in the cache, not allowed": {func(f *fixture, h, nas string) (*downloads.Download, Rule, []string) {
			p := f.file("../nas/Pack/e1.mkv.part")
			f.file("../cache/Pack/e1.mkv")
			return f.picked(me, h, whole, filepath.Dir(p), downloads.StatusPaused), mounts{}, []string{p}
		}, Torrent{DeletedFiles: 1, Kept: kept(ReasonOutside, 1)}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			nas := filepath.Join(filepath.Dir(f.dl), "nas")
			f.must(os.Mkdir(nas, 0o700))
			h := f.torrent("Pack", "e1.mkv")
			d, m, stays := tc.set(f, h, nas)
			rep := f.removeWith(m, d)
			f.want(true, stays...)
			tc.want.InfoHash = h
			f.wantTorrents(rep, tc.want)
			if len(tc.want.Kept) == 0 {
				f.want(false, filepath.Join(f.data, "Pack", "e1.mkv"), filepath.Join(nas, "Pack"), filepath.Join(nas, "films", "Pack"))
				f.want(true, nas)
			}
		})
	}
}

// Two users downloaded the torrent into the same folder: the files go with the
// last of them.
func TestRemoveOwned_TwoUsersInOneMount(t *testing.T) {
	f := newFixture(t)
	h := f.torrent("Pack", "e1.mkv")
	p := f.file("../nas/Pack/e1.mkv")
	nas := filepath.Dir(filepath.Dir(p))
	mine := f.picked(me, h, whole, filepath.Dir(p), downloads.StatusCompleted)
	theirs := f.picked(other, h, whole, filepath.Dir(p), downloads.StatusCompleted)
	f.wantTorrents(f.removeWith(mounts{nas}, mine), Torrent{InfoHash: h, Kept: kept(ReasonInUse, 1)})
	f.want(true, p)
	if !f.hasRow(theirs) {
		t.Error("the other user's row is gone")
	}
	f.wantTorrents(f.removeWith(mounts{nas}, theirs), Torrent{InfoHash: h, DeletedFiles: 1, Kept: []Kept{}})
	f.want(false, p)
}

// A mount that hangs is asked once, not once per file.
func TestRootFor_StopsAskingAMountThatHangs(t *testing.T) {
	f := newFixture(t)
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	refs, asked := New(f.cfg).newDataRefs(nil), atomic.Int32{}
	old := boundedfs.Default
	stuck := func(string) (os.FileInfo, error) { asked.Add(1); <-hang; return nil, syscall.EIO }
	boundedfs.Default = boundedfs.NewWith(20*time.Millisecond, stuck, stuck)
	t.Cleanup(func() { boundedfs.Default = old })
	refs.ofUser, refs.rule = true, mounts{"/nas"}
	d := downloads.Download{CompletionDest: "/nas/Pack"}
	for _, path := range []string{"/nas/Pack/e1.mkv", "/nas/Pack/e2.mkv"} {
		if _, err := refs.rootFor(d, dataFile{path: path}); !errors.Is(err, errOffline) {
			t.Errorf("%s: %v", path, err)
		}
	}
	if n := asked.Load(); n != 1 {
		t.Errorf("the mount was asked %d times", n)
	}
}

// One row stands for its torrent; archived rows only go from the archive, and
// what they use stays with them.
func TestRemoveOwned_WholeTorrent(t *testing.T) {
	f := newFixture(t)
	h := f.torrent("Pack", "e1.mkv", "e2.mkv", "e3.mkv")
	e := []string{f.file("a/Pack/e1.mkv"), f.file("a/Pack/e2.mkv"), f.file("a/Pack/e3.mkv")}
	a, b, archived := f.done(me, h, 0, e[0]), f.done(me, h, 1, e[1]), f.done(me, h, 2, e[2])
	_, err := f.st.SetArchivedScoped(context.Background(), me, archived.ID, false, true)
	f.must(err)
	rep := f.remove(a)
	f.want(false, e[0], e[1])
	f.want(true, e[2])
	if rep.Deleted != 2 || rep.Total != 2 || f.hasRow(b) || !f.hasRow(archived) {
		t.Errorf("report = %+v", rep)
	}
	f.wantTorrents(rep, Torrent{InfoHash: h, DeletedFiles: 2, Kept: []Kept{}})

	again := f.done(me, h, 0, f.file("a/Pack/e1.mkv"))
	rep = f.remove(archived)
	f.want(false, e[0], e[2])
	if f.hasRow(archived) || f.hasRow(again) {
		t.Error("from the archive every row goes")
	}
	f.wantTorrents(rep, Torrent{InfoHash: h, DeletedFiles: 2, Kept: []Kept{}})
}

// The RPC goes through Purge: an archived row keeps its files there, and no mount counts.
func TestPurge_KeepsTheRPCRules(t *testing.T) {
	f := newFixture(t)
	h := f.torrent("Pack", "e1.mkv")
	p, q := f.file("a/film.mkv"), f.file("../nas/Pack/e1.mkv")
	d := f.done(me, f.film("a"), 0, p)
	_, err := f.st.SetArchivedScoped(context.Background(), me, d.ID, false, true)
	f.must(err)
	f.picked(me, h, whole, filepath.Dir(q), downloads.StatusCompleted)
	all, err := f.st.ListAllStrict(context.Background())
	f.must(err)
	purger := New(f.cfg)
	removed, remaining, err := purger.DeleteRows(all, func(downloads.Download) bool { return true })
	f.must(err)
	got := map[Reason]bool{}
	for _, r := range purger.Purge(removed, remaining) {
		for _, k := range r.Kept {
			got[k.Reason] = true
		}
	}
	f.want(true, p, q)
	if !got[ReasonArchived] || !got[ReasonOutside] {
		t.Errorf("reasons = %v", got)
	}
}
