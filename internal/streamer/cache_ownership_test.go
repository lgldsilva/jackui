package streamer

import (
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
	r := reservedSearch{ctx: t.Context(), same: map[uint64][]os.FileInfo{inodeOf(fi): {fi}}}
	if held, err := r.leadsThere(filepath.Join(dir, "Serie")); err != nil || !held {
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
	if held, err := r.leadsThere(filepath.Join(dir, "Serie")); err != nil || !held {
		t.Errorf("a file: held = %v, %v", held, err)
	}
	r.same = nil
	if held, err := r.leadsThere(filepath.Join(dir, "Serie")); err != nil || held {
		t.Errorf("nothing there: held = %v, %v", held, err)
	}
}

func TestCacheTTL_WaitsForADeletionInProgress(t *testing.T) {
	f := newTTLFixture(t)
	f.entry("old.mkv", 90*day)
	f.s.ttl.emptying.Lock()
	f.s.expireStaleCache(f.now)
	f.s.ttl.emptying.Unlock()
	f.want("old.mkv", true)
}
