package downloadpurge

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

func (f *fixture) copyOf(path string) Copy {
	f.t.Helper()
	info, err := os.Lstat(path)
	f.must(err)
	return Copy{path, info}
}

func (f *fixture) removeCopy(target, kept string) (CopyRemoval, error) {
	f.t.Helper()
	return New(f.cfg).RemoveCopy(context.Background(), f.copyOf(target), f.copyOf(kept))
}

// pair is two equal files, one in a user's folder and one in the library.
func (f *fixture) pair() (a, b string) { return f.file("a/film.mkv"), f.file("../library/copy.mkv") }

func (f *fixture) wantCopyKept(why Reason, target, kept string) {
	f.t.Helper()
	for _, do := range []func() error{
		func() error { return New(f.cfg).CheckCopy(f.copyOf(target), f.copyOf(kept)) },
		func() error { _, err := f.removeCopy(target, kept); return err },
	} {
		if err := do(); err == nil || ReasonOf(err) != why {
			f.t.Errorf("err = %v, want %s", err, why)
		}
		f.want(true, target, kept)
	}
}

func TestRemoveCopy(t *testing.T) {
	done := downloads.StatusCompleted
	for name, tc := range map[string]struct {
		set  func(f *fixture, a, b string) *downloads.Download // the row that must go
		last bool
	}{
		"no download": {func(*fixture, string, string) *downloads.Download { return nil }, false},
		"a finished download": {func(f *fixture, a, _ string) *downloads.Download {
			return f.done(me, f.film("film"), 0, a)
		}, true},
		"the only file of a whole torrent": {func(f *fixture, a, _ string) *downloads.Download {
			return f.done(other, f.film("film"), whole, a)
		}, true},
		"the copy that stays is somebody's download of the same torrent": {func(f *fixture, a, b string) *downloads.Download {
			h := f.film("film")
			f.done(other, h, 0, b)
			return f.done(me, h, 0, a)
		}, false},
		"the copy that stays is part of a finished pack": {func(f *fixture, _, b string) *downloads.Download {
			f.done(other, f.torrent("library", "copy.mkv", "x.nfo"), whole, filepath.Dir(b))
			return nil
		}, false},
		"another file of the torrent": {func(f *fixture, a, _ string) *downloads.Download {
			h := f.torrent("Pack", "film.mkv", "e2.mkv")
			f.row(other, h, 1, f.file("b/e2.mkv"), done)
			return f.done(me, h, 0, a)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			a, b := f.pair()
			row := tc.set(f, a, b)
			got, err := f.removeCopy(a, b)
			f.must(err)
			f.want(false, a)
			f.want(true, b)
			if (got.Row == nil) != (row == nil) || got.Last != tc.last || got.RowErr != nil {
				t.Fatalf("got %+v", got)
			}
			if row != nil && f.hasRow(row) {
				t.Error("its row is left")
			}
			if row == nil {
				return
			}
			if left, err := f.st.ListAll(t.Context()); err != nil || len(left) > 1 {
				t.Errorf("rows left: %v %v", left, err)
			}
		})
	}
}

// Whatever holds for the file to delete holds for the one that stays.
func TestRemoveCopy_InUse(t *testing.T) {
	for name, tc := range map[string]struct {
		set  func(f *fixture, used string)
		why  Reason
		stay Reason // for the one that stays, when it is another
	}{
		"a paused download goes there": {func(f *fixture, used string) {
			f.picked(me, f.film("film"), 0, filepath.Dir(used), downloads.StatusPaused)
		}, ReasonInUse, ""},
		"a hard link of the file a download writes": {func(f *fixture, used string) {
			dest := filepath.Join(f.dl, "b", "film.mkv")
			f.must(os.MkdirAll(filepath.Dir(dest), 0o700))
			f.must(os.Link(used, dest))
			f.row(me, f.film("film"), 0, dest, downloads.StatusDownloading)
		}, ReasonInUse, ReasonHardLink},
		"a hard link nobody knows": {func(f *fixture, used string) {
			f.must(os.Link(used, filepath.Join(f.data, "x")))
		}, ReasonHardLink, ""},
		"a finished download that is seeding": {func(f *fixture, used string) {
			h := f.film("film")
			f.done(me, h, 0, used)
			f.activate(h)
		}, ReasonActive, ""},
		"seeding by a path with a symlink": {func(f *fixture, used string) {
			f.must(os.Symlink(filepath.Dir(used), filepath.Join(f.dl, "alias")))
			h := f.film(strings.TrimSuffix(filepath.Base(used), ".mkv"))
			d := f.done(me, h, 0, filepath.Join(f.dl, "alias", filepath.Base(used)))
			resolve := func(metainfo.Hash, []string) map[int]string { return map[int]string{0: d.FilePath} }
			f.s.SetFileLayoutResolver(resolve)
			f.s.SetFilePathResolver(func(metainfo.Hash, int) (string, bool) { return d.FilePath, true })
			f.activate(h)
		}, ReasonActive, ""},
		"seeding, its hash in capitals": {func(f *fixture, used string) {
			h := f.film("film")
			f.done(me, strings.ToUpper(h), 0, used)
			f.activate(h)
		}, ReasonActive, ""},
		"a pack that is seeding": {func(f *fixture, used string) {
			h := f.torrent("Pack", filepath.Base(used), "x.nfo")
			f.done(me, h, whole, filepath.Dir(used))
			f.activate(h)
		}, ReasonInUse, ReasonActive},
		"a pack being checked there, its row still without a place": {func(f *fixture, used string) {
			dir := filepath.Dir(used)
			h := f.torrent(filepath.Base(dir), filepath.Base(used), "x.nfo")
			f.row(me, h, whole, "", downloads.StatusDownloading)
			_, err := f.s.EnsureActiveForDownload(f.t.Context(), "magnet:?xt=urn:btih:"+h, streamer.DownloadStorageSpec{BaseDir: filepath.Dir(dir)})
			f.must(err)
		}, ReasonActive, ""},
		"a publication reads it": {func(f *fixture, used string) {
			h := f.film("film")
			f.done(me, h, 0, used)
			f.publish(h, 0)
		}, ReasonPublishing, ""},
		"a move": {func(f *fixture, used string) { f.cfg.Moves = moving{used} }, ReasonMoving, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			a, b := f.pair()
			tc.set(f, a)
			f.wantCopyKept(tc.why, a, b)
			f.wantCopyKept(cmp.Or(tc.stay, tc.why), b, a)
		})
	}
}

// moving lists a move that never ends.
type moving []string

func (m moving) MovingPaths() []string { return m }
func (moving) Freeze() func()          { return func() { /* nothing starts */ } }

func (f *fixture) activate(hash string) metainfo.Hash {
	f.t.Helper()
	id, err := f.s.EnsureActive(f.t.Context(), "magnet:?xt=urn:btih:"+hash)
	f.must(err)
	return id
}

func (f *fixture) publish(hash string, index int) {
	f.t.Helper()
	_, err := f.pool.ExecContext(f.t.Context(), `INSERT INTO publication_intents (id, idempotency_key, owner_id, source_node_id, source_path, asset_id, asset_version, destination_id,
		target_account_id, content_size, content_digest_algorithm, content_digest, state, revision, display_name)
		VALUES ('i', 'i', 1, 'n', $1, 'i', 'v', 'd', 'acct', 5, 'sha256', repeat('a', 64), 'staged', 1, 'x')`, fmt.Sprintf("torrent/%s/%d", hash, index))
	f.must(err)
}

// A finished pack would be left with a hole, and nothing is taken from two people.
func TestRemoveCopy_NotOnlyTheTargetsOwn(t *testing.T) {
	for name, set := range map[string]func(f *fixture, target string){
		"part of a finished pack": func(f *fixture, target string) {
			f.done(me, f.torrent("Pack", filepath.Base(target), "x.nfo"), whole, filepath.Dir(target))
		},
		"part of a pack nothing is known about": func(f *fixture, target string) {
			f.done(me, hash("c"), whole, filepath.Dir(target))
		},
		"also another user's download": func(f *fixture, target string) {
			f.done(me, f.film("film"), 0, target)
			f.done(other, hash("b"), 0, target)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			a, b := f.pair()
			set(f, a)
			f.wantCopyKept(ReasonInUse, a, b)
		})
	}
}

// bind makes namesOf tell that dir is also mounted at alias.
func bind(t *testing.T, dir, alias string) {
	t.Helper()
	old := namesOf
	t.Cleanup(func() { namesOf = old })
	namesOf = func(resolved string) ([]string, error) {
		names, err := old(resolved)
		if rel, e := filepath.Rel(alias, resolved); e == nil && filepath.IsLocal(rel) {
			names = append(names, filepath.Join(dir, rel))
		}
		return names, err
	}
}

// Regression: with only a folder inside the cache, or inside a download, mounted
// somewhere else, no folder above the file tells where it really is.
func TestRemoveCopy_FolderMountedElsewhere(t *testing.T) {
	t.Run("of the cache", func(t *testing.T) {
		f := newFixture(t)
		a, b := f.pair()
		bind(t, filepath.Join(f.data, "Pack", "sub"), filepath.Dir(b))
		f.wantCopyKept(ReasonCacheOnly, a, b)
		if _, err := f.removeCopy(b, a); err != nil {
			t.Errorf("the cached one may go: %v", err)
		}
	})
	t.Run("of a download", func(t *testing.T) {
		f := newFixture(t)
		a, b := f.pair()
		bind(t, filepath.Join(f.dl, "b", "Pack", "sub"), filepath.Dir(a))
		f.must(os.MkdirAll(filepath.Join(f.dl, "b", "Pack"), 0o700))
		f.picked(me, hash("c"), whole, filepath.Join(f.dl, "b", "Pack"), downloads.StatusDownloading)
		f.wantCopyKept(ReasonInUse, a, b)
		f.wantCopyKept(ReasonInUse, b, a)
	})
	t.Run("of a torrent that runs from the cache", func(t *testing.T) {
		f := newFixture(t)
		a, b := f.pair()
		bind(t, filepath.Join(f.data, "Pack"), filepath.Dir(a))
		f.activate(f.torrent("Pack", "film.mkv", "x.nfo"))
		f.wantCopyKept(ReasonActive, a, b)
	})
	t.Run("nobody knows", func(t *testing.T) {
		f := newFixture(t)
		a, b := f.pair()
		old := namesOf
		t.Cleanup(func() { namesOf = old })
		namesOf = func(string) ([]string, error) { return nil, os.ErrInvalid }
		f.wantCopyKept(ReasonFailed, a, b)
	})
}

func TestRemoveCopy_InTheCache(t *testing.T) {
	f := newFixture(t)
	a, _ := f.pair()
	b := f.file("../cache/film.mkv")
	f.wantCopyKept(ReasonCacheOnly, a, b)
	f.must(os.Symlink(f.data, filepath.Join(f.dl, "alias")))
	f.wantCopyKept(ReasonCacheOnly, a, filepath.Join(f.dl, "alias", "film.mkv"))
	if _, err := f.removeCopy(b, a); err != nil {
		t.Errorf("the cached one may go: %v", err)
	}
	f.want(false, b)
	f.want(true, a)
}

// Regression: a removal takes its rows first. Until its files are gone they look
// like nobody's, and a cleanup kept one that was about to go and deleted the other.
func TestRemoveCopy_WhileDownloadsAreRemoved(t *testing.T) {
	f := newFixture(t)
	a, b := f.file("a/film.mkv"), f.file("a/copy.mkv")
	d := f.done(me, f.film("copy"), 0, b)
	var why Reason
	f.removeWith(&later{mounts: mounts{f.dl}, do: func() {
		if f.hasRow(d) {
			t.Error("the row should be gone by now")
		}
		_, err := f.removeCopy(a, b)
		why = ReasonOf(err)
	}}, d)
	if why != ReasonRemoving {
		t.Errorf("reason %q", why)
	}
	f.want(true, a)
	f.want(false, b)
	if _, err := New(f.cfg).RemoveCopy(t.Context(), f.copyOf(a), f.copyOf(f.file("a/copy.mkv"))); err != nil {
		t.Errorf("afterwards it goes on: %v", err)
	}
}

// And the other way round: a removal that starts waits for the cleanup. Without that
// both files go, each one because of the other.
func TestRemoveCopy_RemovalWaits(t *testing.T) {
	f := newFixture(t)
	a, b := f.file("a/film.mkv"), f.file("a/copy.mkv")
	d := f.done(me, f.film("copy"), 0, b)
	removed := make(chan struct{})
	p := New(f.cfg)
	p.renamed = func() {
		go func() { defer close(removed); f.remove(d) }()
		for removing.TryRLock() { // fails as soon as the cleanup has it to itself
			removing.RUnlock()
			t.Error("removals do not wait")
			break
		}
		select {
		case <-removed:
			t.Error("the removal ended while its file was the copy to stay")
		case <-time.After(200 * time.Millisecond):
		}
		f.want(true, b)
		if !f.hasRow(d) {
			t.Error("the row went while its file was the copy to stay")
		}
	}
	_, err := p.RemoveCopy(t.Context(), f.copyOf(a), f.copyOf(b))
	f.must(err)
	await(t, "the end of the removal", removed)
	f.want(false, a, b) // both were asked for, one after the other
	if f.hasRow(d) {
		t.Error("the removal never happened")
	}
}

// A torrent somebody still has goes on; one nobody has loses its persisted seed too.
func TestRemoveCopy_StopsOnlyALastDownload(t *testing.T) {
	f := newFixture(t)
	a, b := f.pair()
	h := f.torrent("Pack", "film.mkv", "e2.mkv")
	mine := f.done(me, h, 0, a)
	theirs := f.done(other, h, 1, f.file("b/e2.mkv"))
	stopped := &stops{}
	f.cfg.Remover = stopped
	_, err := f.removeCopy(a, b)
	f.must(err)
	if len(*stopped) != 0 || f.hasRow(mine) || !f.hasRow(theirs) {
		t.Errorf("stopped %v", *stopped)
	}
	a = f.file("a/film.mkv")
	f.must(f.st.Delete(t.Context(), other, theirs.ID))
	mine = f.done(me, h, 0, a)
	_, err = f.removeCopy(a, b)
	f.must(err)
	if len(*stopped) != 1 || (*stopped)[0] != mine.ID {
		t.Errorf("stopped %v, want %d", *stopped, mine.ID)
	}
}

type stops []int

func (s *stops) Remove(id int, _ string) { *s = append(*s, id) }
