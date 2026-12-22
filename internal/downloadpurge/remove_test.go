package downloadpurge

import (
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec // BitTorrent v1
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transfer"
)

const (
	me, other = 1, 2
	whole     = downloads.FileIndexWholeTorrent
	payload   = "payload"
)

// fixture is a Purger over a real store and temp folders.
type fixture struct {
	t        *testing.T
	cfg      Config
	pool     *sql.DB
	st       *downloads.Store
	s        *streamer.Streamer
	dl, data string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	base := t.TempDir()
	pool := dbtest.NewDB(t)
	dbtest.SeedUsers(t, pool, me, other)
	st, err := downloads.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, pool: pool, st: st, dl: filepath.Join(base, "dl"), data: filepath.Join(base, "cache")}
	for _, dir := range []string{f.dl, f.data} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if f.s, err = streamer.NewOfflineForTesting(f.data); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.s.Client().Close() })
	f.cfg = Config{Store: st, Streamer: f.s, DataDir: f.data, DownloadDir: f.dl}
	return f
}

func (f *fixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

// torrent caches the metainfo of a pack whose files all hold the payload, one
// piece each; without files, of the single file name.
func (f *fixture) torrent(name string, files ...string) string {
	f.t.Helper()
	info := metainfo.Info{Name: name, PieceLength: int64(len(payload)), Pieces: pieces(max(1, len(files)))}
	if len(files) == 0 {
		info.Length = int64(len(payload))
	}
	for _, rel := range files {
		info.Files = append(info.Files, metainfo.FileInfo{Path: strings.Split(rel, "/"), Length: int64(len(payload))})
	}
	return f.cache(info)
}

// film is the torrent of one file called name.
func (f *fixture) film(name string) string { return f.torrent(name + ".mkv") }

// pieces are the hashes of n files that hold the payload, at a piece each.
func pieces(n int) []byte {
	sum := sha1.Sum([]byte(payload)) //nolint:gosec // BitTorrent v1
	return bytes.Repeat(sum[:], n)
}

func sha1Of(s string) []byte {
	sum := sha1.Sum([]byte(s)) //nolint:gosec // BitTorrent v1
	return sum[:]
}

func (f *fixture) cache(info metainfo.Info) string {
	f.t.Helper()
	raw, err := bencode.Marshal(info)
	f.must(err)
	var buf bytes.Buffer
	f.must((&metainfo.MetaInfo{InfoBytes: raw}).Write(&buf))
	hash, _, err := f.s.ImportTorrentBytes(buf.Bytes())
	f.must(err)
	return hash
}

func (f *fixture) file(rel string) string {
	f.t.Helper()
	p := filepath.Join(f.dl, rel)
	f.must(os.MkdirAll(filepath.Dir(p), 0o700))
	f.must(os.WriteFile(p, []byte(payload), 0o600))
	return p
}

func (f *fixture) row(user int, hash string, index int, path, status string) *downloads.Download {
	f.t.Helper()
	ctx := context.Background()
	d, err := f.st.Create(ctx, downloads.Download{UserID: user, InfoHash: hash, FileIndex: index, FilePath: path, Magnet: "magnet:?xt=urn:btih:" + hash})
	f.must(err)
	f.must(f.st.SetStatus(ctx, user, d.ID, status))
	return d
}

func (f *fixture) done(user int, hash string, index int, path string) *downloads.Download {
	f.t.Helper()
	return f.row(user, hash, index, path, downloads.StatusCompleted)
}

func (f *fixture) remove(rows ...*downloads.Download) Report {
	f.t.Helper()
	ids := make([]int, 0, len(rows))
	for _, d := range rows {
		ids = append(ids, d.ID)
	}
	rep, err := New(f.cfg).RemoveOwned(Request{Owner: me, IDs: ids})
	f.must(err)
	return rep
}

func (f *fixture) hasRow(d *downloads.Download) bool {
	f.t.Helper()
	got, err := f.st.Get(context.Background(), d.UserID, d.ID)
	return err == nil && got != nil
}

func (f *fixture) want(there bool, paths ...string) {
	f.t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); (err == nil) != there {
			f.t.Errorf("%q: on disk = %v, want %v", p, err == nil, there)
		}
	}
}

func (f *fixture) wantTorrents(rep Report, want ...Torrent) {
	f.t.Helper()
	if len(rep.Torrents) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(rep.Torrents, want) {
		f.t.Errorf("torrents = %+v\nwant %+v", rep.Torrents, want)
	}
}

func hash(c string) string { return strings.Repeat(c, 40) }

func kept(reason Reason, files int) []Kept { return []Kept{{reason, files}} }

// Every row of a pack goes in one request: none of them holds the others' files.
func TestRemoveOwned_SiblingsOfOneRequest(t *testing.T) {
	f := newFixture(t)
	h := f.torrent("Pack", "e1.mkv", "e2.mkv")
	e1, e2 := f.file("a/Pack/e1.mkv"), f.file("a/Pack/e2.mkv")
	a, b := f.done(me, h, 0, e1), f.done(me, h, 1, e2)
	rep := f.remove(a, b)
	f.want(false, e1, e2)
	f.wantTorrents(rep, Torrent{InfoHash: h, DeletedFiles: 2, Kept: []Kept{}})
	if rep.Deleted != 2 || rep.Total != 2 || len(rep.Skipped) != 0 {
		t.Errorf("report = %+v", rep)
	}
	if f.hasRow(a) || f.hasRow(b) {
		t.Error("the rows must be gone")
	}
}

// Another user's id (or an unknown one) is left alone and told apart from the
// rows that went.
func TestRemoveOwned_NeverTouchesAnotherUsersRow(t *testing.T) {
	f := newFixture(t)
	theirs, mine := f.file("b/film.mkv"), f.file("a/film.mkv")
	foreign := f.done(other, f.film("b"), 0, theirs)
	rep := f.remove(foreign, f.done(me, f.film("a"), 0, mine), &downloads.Download{ID: 999999})
	f.want(true, theirs)
	f.want(false, mine)
	if !f.hasRow(foreign) {
		t.Error("the other user's row is gone")
	}
	if rep.Deleted != 1 || !reflect.DeepEqual(rep.Skipped, []int{foreign.ID, 999999}) {
		t.Errorf("report = %+v", rep)
	}
}

func TestRemoveOwned_ReasonsFilesStay(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		set  func(f *fixture) (*downloads.Download, string) // the row removed, and a file that stays
		want []Kept
	}{
		"shared with another user": {func(f *fixture) (*downloads.Download, string) {
			p := f.file("a/film.mkv")
			f.done(other, f.film("b"), 0, p)
			return f.done(me, f.film("a"), 0, p), p
		}, kept(ReasonInUse, 1)},
		"still active": {func(f *fixture) (*downloads.Download, string) {
			h := f.torrent("Pack", "e1.mkv")
			id, err := f.s.EnsureActive(ctx, "magnet:?xt=urn:btih:"+h)
			f.must(err)
			f.s.UnregisterDownload("Pack")
			f.s.AcquireViewer(id)
			p := f.file("a/Pack/e1.mkv")
			return f.done(me, h, whole, filepath.Dir(p)), p
		}, kept(ReasonActive, 1)},
		"promoted by hand": {func(f *fixture) (*downloads.Download, string) {
			f.cfg.SharedDir = filepath.Join(f.dl, "library")
			p := f.file("library/film.mkv")
			return f.done(me, f.film("a"), 0, p), p
		}, kept(ReasonPromoted, 1)},
		"outside the roots": {func(f *fixture) (*downloads.Download, string) {
			p := f.file("../elsewhere/film.mkv")
			return f.done(me, f.film("a"), 0, p), p
		}, kept(ReasonOutside, 1)},
		"symlink": {func(f *fixture) (*downloads.Download, string) {
			target, link := f.file("../elsewhere/film.mkv"), filepath.Join(f.dl, "film.mkv")
			f.must(os.Symlink(target, link))
			return f.done(me, f.film("a"), 0, link), target
		}, kept(ReasonSymlink, 1)},
		"published copy": {func(f *fixture) (*downloads.Download, string) {
			p := f.file("drive/film.mkv")
			boundedfs.DriveMounts.SetRoots([]string{filepath.Dir(p)})
			f.t.Cleanup(func() { boundedfs.DriveMounts.SetRoots(nil) })
			return f.done(me, f.film("a"), 0, p), p
		}, kept(ReasonDriveCopy, 1)},
		"seeded from a published copy": {func(f *fixture) (*downloads.Download, string) {
			p := f.file("a/film.mkv")
			d, err := f.st.CreateSeedingFromFile(ctx, downloads.Download{UserID: me, InfoHash: f.film("a"), FilePath: p, Magnet: "m"})
			f.must(err)
			return d, p
		}, kept(ReasonDriveCopy, 0)},
		"linked": {func(f *fixture) (*downloads.Download, string) {
			p := f.file("a/film.mkv")
			d, err := f.st.CreateLinked(ctx, downloads.Download{UserID: me, InfoHash: f.film("a"), Magnet: "m"}, p, 7)
			f.must(err)
			return d, p
		}, kept(ReasonLinked, 0)},
		"no metainfo": {func(f *fixture) (*downloads.Download, string) {
			p := f.file("a/Pack/e1.mkv")
			return f.done(me, hash("a"), whole, filepath.Dir(p)), p
		}, kept(ReasonNoMetainfo, 0)},
		"another file there": {func(f *fixture) (*downloads.Download, string) {
			p := f.file("a/Pack/e1.mkv")
			f.must(os.WriteFile(p, []byte("of another size"), 0o600))
			return f.done(me, f.torrent("Pack", "e1.mkv"), whole, filepath.Dir(p)), p
		}, kept(ReasonOtherFile, 1)},
		"being moved": {func(f *fixture) (*downloads.Download, string) {
			p := f.file("a/film.mkv")
			f.cfg.Moves = moves{p}
			return f.done(me, f.film("a"), 0, p), p
		}, kept(ReasonMoving, 1)},
		"the disk refuses": {func(f *fixture) (*downloads.Download, string) {
			if os.Geteuid() == 0 {
				f.t.Skip("root ignores folder permissions")
			}
			p := f.file("a/film.mkv")
			f.must(os.Chmod(filepath.Dir(p), 0o500))                     //nolint:gosec // read-only on purpose
			f.t.Cleanup(func() { _ = os.Chmod(filepath.Dir(p), 0o700) }) //nolint:gosec // test folder
			return f.done(me, f.film("a"), 0, p), p
		}, kept(ReasonReadOnly, 1)},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			d, stays := tc.set(f)
			rep := f.remove(d)
			f.want(true, stays)
			if f.hasRow(d) {
				t.Error("the row must leave the list all the same")
			}
			f.wantTorrents(rep, Torrent{InfoHash: d.InfoHash, Kept: tc.want})
		})
	}
}

type moves []string

func (m moves) MovingPaths() []string { return m }
func (m moves) Freeze() func()        { return func() { /* they never change */ } }

var _ MoveLister = (*transfer.Tracker)(nil)

// Part of a pack is held by somebody else: what went and what stayed are both told.
func TestRemoveOwned_PartialResult(t *testing.T) {
	f := newFixture(t)
	h := f.torrent("Pack", "e1.mkv", "e2.mkv")
	e1, e2 := f.file("a/Pack/e1.mkv"), f.file("a/Pack/e2.mkv")
	_, err := f.st.CreateLinked(context.Background(), downloads.Download{UserID: other, InfoHash: f.film("b"), Magnet: "m"}, e2, 7)
	f.must(err)
	rep := f.remove(f.done(me, h, whole, filepath.Dir(e1)))
	f.want(false, e1)
	f.want(true, e2)
	f.wantTorrents(rep, Torrent{InfoHash: h, DeletedFiles: 1, Kept: kept(ReasonInUse, 1)})
}

// Seeding or half downloaded: the torrent stops and its data goes.
func TestRemoveOwned_SeedingAndUnfinished(t *testing.T) {
	f := newFixture(t)
	h := f.torrent("Pack", "e1.mkv", "e2.mkv")
	e1 := f.file("a/Pack/e1.mkv")
	id, err := f.s.EnsureActive(context.Background(), "magnet:?xt=urn:btih:"+h)
	f.must(err)
	f.s.UnregisterDownload("Pack")
	seeding := f.done(me, h, whole, filepath.Dir(e1))

	h2 := f.torrent("Other", "x.mkv")
	part := f.file("a/Other/x.mkv.part")
	running := f.row(me, h2, whole, "", downloads.StatusDownloading)
	f.must(f.st.SetCompletionDest(context.Background(), me, running.ID, filepath.Dir(part)))

	rep := f.remove(seeding, running)
	f.want(false, e1, part)
	if f.s.IsActive(id) {
		t.Error("the torrent still runs")
	}
	f.wantTorrents(rep, Torrent{InfoHash: h, DeletedFiles: 1, Kept: []Kept{}}, Torrent{InfoHash: h2, DeletedFiles: 1, Kept: []Kept{}})
}

// Files already gone are neither deleted nor kept, inside the roots or not.
func TestRemoveOwned_MissingFiles(t *testing.T) {
	f := newFixture(t)
	rep := f.remove(f.done(me, f.film("a"), 0, filepath.Join(f.dl, "a", "gone.mkv")), f.done(me, f.film("b"), 0, "/nowhere/gone.mkv"))
	f.wantTorrents(rep, Torrent{InfoHash: f.film("a"), Kept: []Kept{}}, Torrent{InfoHash: f.film("b"), Kept: []Kept{}})
}

// A renamed film goes with the folder made for it.
func TestRemoveOwned_RenamedFilm(t *testing.T) {
	f := newFixture(t)
	film := f.file("a/Film (2020)/Film (2020).mkv")
	rep := f.remove(f.done(me, f.film("a"), 0, film))
	f.want(false, filepath.Dir(film))
	f.want(true, f.dl)
	f.wantTorrents(rep, Torrent{InfoHash: f.film("a"), DeletedFiles: 1, Kept: []Kept{}})
}

// A row the database refuses to delete: every row keeps its place and its files.
func TestRemoveOwned_FailedRow(t *testing.T) {
	f := newFixture(t)
	e1, e2 := f.file("a/e1.mkv"), f.file("a/e2.mkv")
	a, b := f.done(me, f.film("a"), 0, e1), f.done(me, f.film("b"), 0, e2)
	ctx := context.Background()
	for _, q := range []string{
		`CREATE FUNCTION purge_test_refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$`,
		fmt.Sprintf(`CREATE TRIGGER purge_test_refuse BEFORE DELETE ON downloads FOR EACH ROW WHEN (OLD.id = %d) EXECUTE FUNCTION purge_test_refuse()`, b.ID),
	} {
		_, err := f.pool.ExecContext(ctx, q)
		f.must(err)
	}
	t.Cleanup(func() { _, _ = f.pool.ExecContext(ctx, `DROP FUNCTION purge_test_refuse CASCADE`) })
	_, err := New(f.cfg).RemoveOwned(Request{Owner: me, IDs: []int{a.ID, b.ID}})
	if err == nil || !f.hasRow(a) || !f.hasRow(b) {
		t.Errorf("err = %v; want both rows left", err)
	}
	f.want(true, e1, e2)
}

// The database goes away once the rows are deleted: nothing is claimed deleted.
func TestRemoveOwned_DatabaseLostAfterTheRows(t *testing.T) {
	f := newFixture(t)
	p := f.file("a/film.mkv")
	d := f.done(me, f.film("a"), 0, p)
	f.cfg.Remover = remover(func() { _ = f.pool.Close() })
	rep := f.remove(d)
	f.want(true, p)
	f.wantTorrents(rep, Torrent{InfoHash: d.InfoHash, Kept: kept(ReasonFailed, 1)})

	if _, err := New(f.cfg).RemoveOwned(Request{Owner: me, IDs: []int{d.ID}}); err == nil {
		t.Error("want an error when the rows cannot be read")
	}
}

type remover func()

func (r remover) Remove(int, string) { r() }

// The database goes away while a big torrent is being deleted.
func TestRemoveOwned_DatabaseLostBetweenFiles(t *testing.T) {
	f := newFixture(t)
	names := make([]string, batch+3)
	for i := range names {
		names[i] = fmt.Sprintf("e%02d.mkv", i)
		f.file("a/Pack/" + names[i])
	}
	d := f.done(me, f.torrent("Pack", names...), whole, filepath.Join(f.dl, "a", "Pack"))
	p := New(f.cfg)
	p.renamed = func() { _ = f.pool.Close() }
	rep, err := p.RemoveOwned(Request{Owner: me, IDs: []int{d.ID}})
	f.must(err)
	left, err := filepath.Glob(filepath.Join(f.dl, "a", "Pack", "*"))
	f.must(err)
	if len(left) == 0 || len(left) == len(names) || rep.Torrents[0].DeletedFiles != len(names)-len(left) {
		t.Errorf("%d files left, report %+v", len(left), rep.Torrents)
	}
	if got := rep.Torrents[0].Kept; !reflect.DeepEqual(got, kept(ReasonFailed, len(left))) {
		t.Errorf("kept = %+v, %d files left", got, len(left))
	}
}

func TestReasonOf_EveryErrorHasACode(t *testing.T) {
	for _, r := range reasons {
		if got := reasonOf(downloads.Download{}, fmt.Errorf("wrapped: %w", r.err)); got != r.code || got == ReasonFailed {
			t.Errorf("%v = %q, want %q", r.err, got, r.code)
		}
	}
	if got := reasonOf(downloads.Download{}, errors.New("/secret/path: denied")); got != ReasonFailed {
		t.Errorf("unknown error = %q", got)
	}
}

// One look failing is enough: a mount that hangs is not waited for file by file.
func TestAbsent_StopsLookingOnceBlind(t *testing.T) {
	f := newFixture(t)
	refs := New(f.cfg).newDataRefs(nil)
	loop := filepath.Join(t.TempDir(), "loop")
	f.must(os.Symlink(loop, loop))
	if refs.absent(dataFile{path: filepath.Join(loop, "x")}, errOutsideRoots) {
		t.Error("a path that cannot be examined is not known to be absent")
	}
	if refs.absent(dataFile{path: "/nowhere/x"}, errOutsideRoots) {
		t.Error("looked again after failing")
	}
}
