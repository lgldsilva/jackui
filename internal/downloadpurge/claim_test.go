package downloadpurge

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// An older row of another torrent takes the folder of a file already examined.
func TestClaim_AnOlderRowTakesTheFolder(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		folder string
		take   func(f *fixture, id int, dir string) error
	}{
		"as its destination": {"a/Pack", func(f *fixture, id int, dir string) error {
			return f.st.SetCompletionDest(ctx, other, id, dir)
		}},
		"written with a slash": {"a/Pack", func(f *fixture, id int, dir string) error {
			return f.st.SetCompletionDest(ctx, other, id, dir+"/")
		}},
		"finished there": {"a/Pack", func(f *fixture, id int, dir string) error {
			if err := f.st.SetFilePath(ctx, other, id, dir); err != nil {
				return err
			}
			return f.st.SetStatus(ctx, other, id, downloads.StatusCompleted)
		}},
		"a folder further up, what goes there unknown": {"a", func(f *fixture, id int, dir string) error {
			return f.st.SetCompletionDest(ctx, other, id, dir)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			p := f.file("a/Pack/film.mkv")
			h := f.torrent("Pack", "film.mkv", "b.nfo")
			if tc.folder == "a" {
				h = hash("c")
			}
			theirs := f.row(other, h, whole, "", downloads.StatusPaused)
			d := f.done(me, f.torrent("Pack", "film.mkv"), 0, p)
			rep := f.removeWith(&later{mounts: mounts{f.dl}, asked: 1, do: func() {
				f.must(tc.take(f, theirs.ID, filepath.Join(f.dl, tc.folder)))
			}}, d)
			f.want(true, p)
			f.wantTorrents(rep, Torrent{InfoHash: d.InfoHash, Kept: kept(ReasonInUse, 1)})
		})
	}
}

// adding is a move list that starts something once the tables are claimed.
type adding struct{ start func() }

func (adding) MovingPaths() []string { return nil }
func (a adding) Freeze() func()      { a.start(); return func() { /* nothing moves */ } }

// Writers that wait for the claim take every connection there is: the removal needs
// none of them to go on.
func TestClaim_NeedsNoOtherConnection(t *testing.T) {
	f := newFixture(t)
	p := f.file("a/a.mkv")
	d := f.done(me, f.film("a"), 0, p)
	f.pool.SetMaxOpenConns(1)
	added := make(chan error, 3)
	f.cfg.Moves = adding{func() {
		f.pool.SetMaxOpenConns(cap(added)) // the claim has one, the adds wait with the others
		for i := range cap(added) {
			go func() {
				_, err := f.st.Create(context.Background(), downloads.Download{UserID: other, InfoHash: hash("b"), FileIndex: i, Magnet: "m"})
				added <- err
			}()
		}
		time.Sleep(100 * time.Millisecond)
	}}
	start := time.Now()
	f.wantTorrents(f.removeWith(mounts{f.dl}, d), Torrent{InfoHash: d.InfoHash, DeletedFiles: 1, Kept: []Kept{}})
	f.want(false, p)
	for range cap(added) {
		f.must(<-added)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("it took %v", took)
	}
}

func TestClaim_OneConnectionIsEnough(t *testing.T) {
	f := newFixture(t)
	p := f.file("a/a.mkv")
	d := f.done(me, f.film("a"), 0, p)
	f.pool.SetMaxOpenConns(1)
	f.wantTorrents(f.removeWith(mounts{f.dl}, d), Torrent{InfoHash: d.InfoHash, DeletedFiles: 1, Kept: []Kept{}})
	f.want(false, p)
}

// A claim the database let go protects nothing.
func TestClaim_LostWithItsConnection(t *testing.T) {
	f := newFixture(t)
	p := f.file("a/a.mkv")
	d := f.done(me, f.film("a"), 0, p)
	// Examined first, and its .part name: the third question comes under the claim.
	rep := f.removeWith(&later{mounts: mounts{f.dl}, asked: -1, do: func() {
		var gone bool
		f.must(f.pool.QueryRow(`SELECT bool_and(pg_terminate_backend(pid)) FROM pg_locks WHERE locktype = 'advisory' AND mode = 'ExclusiveLock'
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND ((classid::bigint << 32) | objid::bigint) = hashtext('jackui.download_files')::bigint`).Scan(&gone))
	}}, d)
	f.want(true, p)
	f.wantTorrents(rep, Torrent{InfoHash: d.InfoHash, Kept: kept(ReasonFailed, 1)})
}

func TestClaim_ClientDoesNotHoldStill(t *testing.T) {
	old := holdWait
	holdWait = 20 * time.Millisecond
	t.Cleanup(func() { holdWait = old })
	f := newFixture(t)
	p := f.file("a/a.mkv")
	d := f.done(me, f.film("a"), 0, p)
	release, ok := f.s.HoldAdds(0)
	if !ok {
		t.Fatal("not held")
	}
	defer release()
	f.wantTorrents(f.remove(d), Torrent{InfoHash: d.InfoHash, Kept: kept(ReasonActive, 1)})
	f.want(true, p)
	claim, err := f.st.ClaimFiles(t.Context())
	f.must(err)
	claim.Release()
}

// The cache keeps what somebody else has among the favourites.
func TestCache_FavoriteOfAnotherUser(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		user        int
		title, hash string // hash "": the favourite has none
		stays       bool
	}{
		"another user's":          {other, "A title", "same", true},
		"another user's, by name": {other, "Pack", "", true},
		"the caller's own":        {me, "Pack", "same", false},
		"of another torrent":      {other, "Else", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			for _, rpc := range []bool{false, true} {
				f := newFixture(t)
				p, h := f.file("../cache/Pack/film.mkv"), f.torrent("Pack", "film.mkv")
				fav, err := streamer.NewFavorites(f.pool)
				f.must(err)
				if tc.hash != "" {
					tc.hash = h
				}
				f.must(fav.Add(ctx, tc.title, tc.hash, "magnet:?xt=urn:btih:"+h, "", tc.user))
				d := f.row(me, h, whole, filepath.Join(f.data, "Pack"), downloads.StatusPaused)
				var got []Kept
				if rpc {
					got = f.overRPC(d.ID)[0].Kept
				} else {
					got = f.remove(d).Torrents[0].Kept
				}
				f.want(tc.stays, p)
				if tc.stays && !reflect.DeepEqual(got, kept(ReasonFavorite, 1)) {
					t.Errorf("rpc %v: kept = %+v", rpc, got)
				}
			}
		})
	}
}

// A favourite is about the cache, not about the user's own finished download.
func TestFavorite_DoesNotKeepADownload(t *testing.T) {
	f := newFixture(t)
	p := f.file("a/a.mkv")
	d := f.done(me, f.film("a"), 0, p)
	fav, err := streamer.NewFavorites(f.pool)
	f.must(err)
	f.must(fav.Add(context.Background(), "a.mkv", d.InfoHash, "", "", other))
	f.remove(d)
	f.want(false, p)
}

// barredLater refuses the caller from the second refresh on.
type barredLater struct {
	mounts
	refreshes int
}

func (b *barredLater) Refresh(context.Context) bool { b.refreshes++; return b.refreshes < 2 }

// Nobody browses the cache, so only the account itself is asked about.
func TestCache_AccountDisabledMeanwhile(t *testing.T) {
	f := newFixture(t)
	p, h := f.file("../cache/Pack/film.mkv"), f.torrent("Pack", "film.mkv")
	d := f.row(me, h, whole, filepath.Join(f.data, "Pack"), downloads.StatusPaused)
	f.wantTorrents(f.removeWith(&barredLater{}, d), Torrent{InfoHash: h, Kept: kept(ReasonOutside, 1)})
	f.want(true, p)
}

func TestRoots_NetworkDiskInsideTheDownloadFolder(t *testing.T) {
	f := newFixture(t)
	link := filepath.Join(filepath.Dir(f.dl), "link")
	f.must(os.Symlink(f.dl, link))
	old := remoteMounts
	remoteMounts = func() []string { return []string{"/", f.dl + "/nas", f.data} }
	t.Cleanup(func() { remoteMounts = old })
	f.cfg.DownloadDir = link
	r := New(f.cfg).newDataRoots()
	for path, want := range map[string]bool{
		f.dl + "/a.mkv": true, f.dl + "/nasty/a.mkv": true, link + "/a.mkv": true, f.data + "/a.mkv": true,
		f.dl + "/nas": false, f.dl + "/nas/a.mkv": false, link + "/nas/a.mkv": false, "/elsewhere": false,
	} {
		if got := r.isLocal(path); got != want {
			t.Errorf("isLocal(%q) = %v", path, got)
		}
	}
	for fs, want := range map[string]bool{"fuse.rclone": true, "nfs4": true, "cifs": true, "fuse": true, "ext4": false, "fuseblk": false, "nfsd": false} {
		if remoteFS.MatchString(fs) != want {
			t.Errorf("%s: want %v", fs, want)
		}
	}
	old() // whatever this machine has
}

func TestLogLeftovers(t *testing.T) {
	f := newFixture(t)
	old := remoteMounts
	remoteMounts = func() []string { return []string{f.dl + "/nas"} }
	t.Cleanup(func() { remoteMounts = old })
	a, b := f.file("a/"+removingPrefix+"X"), f.file("../cache/Pack/"+removingPrefix+"Y")
	far := f.file("nas/" + removingPrefix + "Z")
	f.file("a/a.mkv")
	if got := New(f.cfg).LogLeftovers(nil); !reflect.DeepEqual(got, []string{a, b}) {
		t.Errorf("found %q", got)
	}
	f.want(true, a, b, far)
	stop := make(chan struct{})
	close(stop)
	if got := New(f.cfg).LogLeftovers(stop); got != nil {
		t.Errorf("found %q while stopping", got)
	}
	remoteMounts = func() []string { return []string{filepath.Dir(f.dl)} }
	if got := New(f.cfg).LogLeftovers(nil); got != nil {
		t.Errorf("found %q on a network disk", got)
	}
}
