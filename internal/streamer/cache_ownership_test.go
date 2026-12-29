package streamer

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func (f *ttlFixture) folder(name string, files ...string) {
	f.t.Helper()
	dir := filepath.Join(f.dir, name)
	for _, file := range files {
		p := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			f.t.Fatal(err)
		}
	}
	at := f.now.Add(-90 * day)
	err := filepath.WalkDir(dir, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(p, at, at)
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

// A folder called like the trash that JackUI did not make, or made and somebody
// else also uses, keeps everything that is not marked.
func TestEmptyExpired_DeletesOnlyWhatJackUIPutThere(t *testing.T) {
	f := newTTLFixture(t)
	f.folder(expiredDir, "film.mkv", "1/x.mkv", "2/y.mkv", "2"+trashMark, "notes"+trashMark, "-/z", "4"+trashMark)
	f.folder(expiredDir+"/3"+trashMark, "a folder, not a mark")
	f.s.emptyExpired()
	for _, kept := range []string{"film.mkv", "1/x.mkv", "2/y.mkv", "2" + trashMark, "notes" + trashMark, "-/z", "3" + trashMark, "4" + trashMark} {
		f.want(filepath.Join(expiredDir, kept), true)
	}
	f.entry("old.mkv", 90*day)
	f.s.expireStaleCache(f.now)
	f.want("old.mkv", false)
	f.s.emptyExpired()
	left, err := os.ReadDir(filepath.Join(f.dir, expiredDir))
	if err != nil || len(left) != 8 {
		t.Errorf("left %v, %v, want the eight foreign entries", left, err)
	}
}

func (f *ttlFixture) trashEmpty() bool {
	left, err := os.ReadDir(filepath.Join(f.dir, expiredDir))
	return err == nil && len(left) == 0
}

func (f *ttlFixture) wantTrashEmpty() {
	f.t.Helper()
	if !f.trashEmpty() {
		f.t.Error("the trash is not empty")
	}
}

func TestEmptyExpired_NeverFollowsALink(t *testing.T) {
	f := newTTLFixture(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "1"+trashMark), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.dir, expiredDir)); err != nil {
		t.Fatal(err)
	}
	f.entry("old.mkv", 90*day)
	f.s.expireStaleCache(f.now)
	f.s.emptyExpired()
	f.want("old.mkv", true)
	if left, _ := os.ReadDir(outside); len(left) != 1 {
		t.Errorf("the linked folder changed: %v", left)
	}
}

// An old .torrent may be called like the folder the finished downloads are in.
func TestCacheTTL_KeepsAnEntryThatLeadsToOtherFiles(t *testing.T) {
	for name, set := range map[string]func(*ttlFixture){
		"a finished download": func(f *ttlFixture) {
			f.sql(`INSERT INTO downloads(user_id, info_hash, file_index, file_size, file_path, name, magnet, status) VALUES(1,'x',0,1,$1,'other','m','completed')`,
				filepath.Join(f.dir, "downloads", "ana", "Film", "film.mkv"))
		},
		"a Drive mount": func(f *ttlFixture) {
			f.sql(`INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id, seed_path) VALUES ('a','l','f',$1)`, filepath.Join(f.dir, "downloads", "ana"))
		},
		"a configured folder": func(f *ttlFixture) {
			f.s.SetCacheReserved(func() []string { return []string{"", "/does/not/exist", filepath.Join(f.dir, "downloads", "ana")} })
		},
		"a configured folder, by a link": func(f *ttlFixture) {
			link := filepath.Join(f.t.TempDir(), "link")
			if err := os.Symlink(filepath.Join(f.dir, "downloads"), link); err != nil {
				f.t.Fatal(err)
			}
			f.s.SetCacheReserved(func() []string { return []string{link} })
		},
		"a finished download, on a Drive mounted over the cache": func(f *ttlFixture) {
			f.sql(`INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id, seed_path) VALUES ('a','l','f',$1)`, f.dir)
			f.sql(`INSERT INTO downloads(user_id, info_hash, file_index, file_size, file_path, name, magnet, status) VALUES(1,'x',0,1,$1,'other','m','completed')`,
				filepath.Join(f.dir, "downloads", "ana", "Film", "film.mkv"))
		},
		"a finished download, by a link": func(f *ttlFixture) {
			link := filepath.Join(f.t.TempDir(), "link")
			if err := os.Symlink(filepath.Join(f.dir, "downloads", "ana"), link); err != nil {
				f.t.Fatal(err)
			}
			f.sql(`INSERT INTO downloads(user_id, info_hash, file_index, file_size, file_path, name, magnet, status) VALUES(1,'x',0,1,$1,'other','m','completed')`,
				filepath.Join(link, "Film", "film.mkv"))
		},
		"a configured folder nobody can read": func(f *ttlFixture) {
			loop := filepath.Join(f.t.TempDir(), "loop")
			if err := os.Symlink(loop, loop); err != nil {
				f.t.Fatal(err)
			}
			f.s.SetCacheReserved(func() []string { return []string{loop} })
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTTLFixture(t)
			f.folder("downloads", "ana/Film/film.mkv")
			f.torrent("downloads")
			set(f)
			f.s.expireStaleCache(f.now)
			f.want("downloads/ana/Film/film.mkv", true)
		})
	}
	f := newTTLFixture(t) // and without any of it, it is an entry like the others
	f.folder("downloads", "ana/Film/film.mkv")
	f.torrent("downloads")
	f.s.SetCacheReserved(func() []string { return []string{t.TempDir()} })
	f.s.expireStaleCache(f.now)
	f.want("downloads", false)
}

// A bind mount shows a folder of the entry elsewhere: only its inode tells.
func TestReservedSearch_KnowsAFolderInsideAnEntry(t *testing.T) {
	dir := t.TempDir()
	inner := filepath.Join(dir, "Serie", "S01")
	if err := os.MkdirAll(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(inner)
	if err != nil {
		t.Fatal(err)
	}
	r := reservedSearch{same: map[uint64][]os.FileInfo{inodeOf(fi): {fi}}}
	if held, err := r.leadsThere(t.Context(), filepath.Join(dir, "Serie")); err != nil || !held {
		t.Errorf("held = %v, %v", held, err)
	}
	film := filepath.Join(inner, "film.mkv")
	if err := os.WriteFile(film, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if fi, err = os.Stat(film); err != nil {
		t.Fatal(err)
	}
	r.same = map[uint64][]os.FileInfo{inodeOf(fi): {fi}}
	if held, err := r.leadsThere(t.Context(), filepath.Join(dir, "Serie")); err != nil || !held {
		t.Errorf("a file: held = %v, %v", held, err)
	}
	r.same = nil
	if held, err := r.leadsThere(t.Context(), filepath.Join(dir, "Serie")); err != nil || held {
		t.Errorf("nothing there: held = %v, %v", held, err)
	}
}

// The size cap and the manual cleaning go by the same rule, with the TTL on or off.
func TestCacheCleaning_KeepsAnEntryThatLeadsToOtherFiles(t *testing.T) {
	film := filepath.Join("downloads", "ana", "Film", "film.mkv")
	cleanings := map[string]func(*ttlFixture){
		"size cap": func(f *ttlFixture) { f.s.gcTick(f.now) },
		"clear all": func(f *ttlFixture) {
			if err := f.s.ClearAll(); err != nil {
				f.t.Error(err)
			}
		},
		"clear one": func(f *ttlFixture) {
			if err := f.s.ClearEntry("downloads"); err == nil {
				f.t.Error("the entry was not refused")
			}
			if err := f.s.ClearEntry("plain.mkv"); err != nil {
				f.t.Error(err)
			}
		},
	}
	sets := map[string]func(*ttlFixture){
		"a finished download": func(f *ttlFixture) {
			f.sql(`INSERT INTO downloads(user_id, info_hash, file_index, file_size, file_path, name, magnet, status) VALUES(1,'x',0,1,$1,'other','m','completed')`, filepath.Join(f.dir, film))
		},
		"a configured folder": func(f *ttlFixture) {
			f.s.SetCacheReserved(func() []string { return []string{filepath.Join(f.dir, "downloads")} })
		},
	}
	for how, clean := range cleanings {
		for what, set := range sets {
			for _, days := range []int{0, 30} {
				t.Run(fmt.Sprintf("%s, %s, TTL %d", how, what, days), func(t *testing.T) {
					f := newTTLFixture(t)
					f.s.SetCacheTTL(days, false)
					f.s.cfg.MaxCacheSize = 1
					f.folder("downloads", filepath.Join("ana", "Film", "film.mkv"))
					f.entry("plain.mkv", 90*day)
					set(f)
					clean(f)
					f.want(film, true)
					f.want("plain.mkv", false)
				})
			}
		}
	}
}

// Nobody could tell what is whose: nothing goes.
func TestCacheCleaning_DeletesNothingInDoubt(t *testing.T) {
	loop := filepath.Join(t.TempDir(), "loop")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	for name, breaks := range map[string]func(*ttlFixture){
		"a folder that cannot be read": func(f *ttlFixture) { f.s.SetCacheReserved(func() []string { return []string{loop} }) },
		"no database":                  func(f *ttlFixture) { _ = f.db.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			f := newTTLFixture(t)
			f.s.cfg.MaxCacheSize = 1
			f.entry("plain.mkv", 90*day)
			breaks(f)
			f.s.enforceCacheLimit()
			if err := f.s.ClearAll(); err == nil {
				t.Error("clear all did not say it failed")
			}
			if err := f.s.ClearEntry("plain.mkv"); err == nil {
				t.Error("clear one did not say it failed")
			}
			f.want("plain.mkv", true)
		})
	}
	f := newTTLFixture(t) // and when it stops answering between two entries
	f.entry("plain.mkv", 90*day)
	f.s.cfg.MaxCacheSize = 1
	entry := []CacheEntry{{Path: "plain.mkv", Size: 9}}
	if left := f.s.evictCandidates(entry, 9, func(string) (bool, error) { return false, os.ErrPermission }); left != 9 {
		t.Errorf("left = %d, want all 9 bytes", left)
	}
	f.want("plain.mkv", true)
}

// What a download that did not finish left in the cache is not kept for ever.
func TestSizeCap_TakesTheRestOfAFailedDownload(t *testing.T) {
	f := newTTLFixture(t)
	f.s.cfg.MaxCacheSize = 1
	f.entry("half.mkv", 90*day)
	f.sql(`INSERT INTO downloads(user_id, info_hash, file_index, file_size, file_path, name, magnet, status) VALUES(1,'x',0,1,$1,'other','m','failed')`, filepath.Join(f.dir, "half.mkv"))
	f.s.enforceCacheLimit()
	f.want("half.mkv", false)
}

func TestCacheTTL_WaitsForADeletionInProgress(t *testing.T) {
	f := newTTLFixture(t)
	f.entry("old.mkv", 90*day)
	f.s.ttl.emptying.Lock()
	f.s.expireStaleCache(f.now)
	f.s.ttl.emptying.Unlock()
	f.want("old.mkv", true)
}
