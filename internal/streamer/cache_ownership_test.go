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
	f.folder(expiredDir, "film.mkv", "1/x.mkv", "2/y.mkv", "notes"+trashMark, "-/z")
	f.folder(expiredDir+"/3"+trashMark, "a folder, not a mark")
	f.s.emptyExpired()
	for _, kept := range []string{"film.mkv", "1/x.mkv", "2/y.mkv", "notes" + trashMark, "-/z", "3" + trashMark} {
		f.want(filepath.Join(expiredDir, kept), true)
	}
	f.entry("old.mkv", 90*day)
	f.s.expireStaleCache(f.now)
	f.want("old.mkv", false)
	f.s.emptyExpired()
	left, err := os.ReadDir(filepath.Join(f.dir, expiredDir))
	if err != nil || len(left) != 6 {
		t.Errorf("left %v, %v, want the six foreign entries", left, err)
	}
}

func TestEmptyExpired_NeverFollowsALink(t *testing.T) {
	f := newTTLFixture(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "1"+trashMark), nil, 0o600); err != nil {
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
		"a configured folder nobody can read": func(f *ttlFixture) {
			f.s.SetCacheReserved(func() []string { return []string{filepath.Join(f.dir, "file", "below")} })
			f.file("file", 0)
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

func TestCacheTTL_WaitsForADeletionInProgress(t *testing.T) {
	f := newTTLFixture(t)
	f.entry("old.mkv", 90*day)
	f.s.ttl.emptying.Lock()
	f.s.expireStaleCache(f.now)
	f.s.ttl.emptying.Unlock()
	f.want("old.mkv", true)
}
