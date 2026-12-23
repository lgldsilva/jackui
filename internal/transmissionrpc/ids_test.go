package transmissionrpc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// got lists the numeric ids torrent-get returns, ascending.
func (f *removeFixture) got(ident rpcIdentity, args map[string]interface{}) []int {
	f.t.Helper()
	args["fields"] = []interface{}{"id"}
	out := []int{}
	for _, raw := range f.call("torrent-get", ident, args).Arguments["torrents"].([]interface{}) {
		out = append(out, raw.(map[string]interface{})["id"].(int))
	}
	slices.Sort(out)
	return out
}

func TestIDs_Selection(t *testing.T) {
	f := newRemoveFixture(t)
	old := func(c byte, user, file int) int {
		d := f.row(downloads.Download{UserID: user, InfoHash: hashOf(c), FileIndex: file})
		return d.ID
	}
	a0, a1, b, bob := old('a', 1, 0), old('a', 1, 1), old('b', 1, 0), old('a', 2, 0)
	alice, admin := rpcIdentity{userID: 1}, rpcIdentity{userID: 1, admin: true}
	mine, everyone := []int{a0, a1, b}, []int{a0, a1, b, bob}

	cases := []struct {
		name  string
		ident rpcIdentity
		ids   interface{}
		want  []int
	}{
		{"absent", alice, nil, mine},
		{"absent, admin", admin, nil, everyone},
		{"empty list", alice, []interface{}{}, []int{}},
		{"number", alice, float64(b), []int{b}},
		{"number of another user", alice, float64(bob), []int{}},
		{"number of another user, admin", admin, float64(bob), []int{bob}},
		{"hash list", alice, []interface{}{hashOf('a')}, []int{a0, a1}},
		{"bare hash", alice, hashOf('b'), []int{b}},
		{"upper-case hash", alice, strings.ToUpper(hashOf('a')), []int{a0, a1}},
		{"admin hash means the admin's own rows", admin, hashOf('a'), []int{a0, a1}},
		{"hash with auth off", sysIdent, hashOf('a'), []int{a0, a1, bob}},
		{"mixed", alice, []interface{}{float64(b), hashOf('a'), "nope", true, nil}, mine},
		{"unknown hash", alice, []interface{}{hashOf('f')}, []int{}},
		{"invalid string", alice, "nope", []int{}},
		{"numeric string", alice, fmt.Sprint(b), []int{}},
		{"fraction", alice, float64(b) + 0.5, []int{}},
		{"zero", alice, float64(0), []int{}},
		{"boolean", alice, true, []int{}},
		{"object", alice, map[string]interface{}{"id": float64(b)}, []int{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := map[string]interface{}{}
			if tc.ids != nil {
				args["ids"] = tc.ids
			}
			if got := f.got(tc.ident, args); !slices.Equal(got, tc.want) {
				t.Errorf("ids %v → %v, want %v", tc.ids, got, tc.want)
			}
		})
	}
}

// An id the server does not understand must not stop, start or relabel
// everything.
func TestIDs_InvalidNeverMeansAll(t *testing.T) {
	f := newRemoveFixture(t)
	ctx := context.Background()
	d, err := f.st.Create(ctx, downloads.Download{UserID: 1, InfoHash: hashOf('a'), Magnet: "magnet:?xt=urn:btih:" + hashOf('a'), Category: "tv"})
	if err != nil {
		t.Fatal(err)
	}
	for _, ids := range []interface{}{hashOf('f'), "nope", []interface{}{"nope"}, true} {
		f.call("torrent-stop", sysIdent, map[string]interface{}{"ids": ids})
		f.call("torrent-set", sysIdent, map[string]interface{}{"ids": ids, "labels": []interface{}{"other"}})
		f.call("torrent-remove", sysIdent, map[string]interface{}{"ids": ids})
		got, err := f.st.Get(ctx, 1, d.ID)
		if err != nil || got.Status != downloads.StatusQueued || got.Category != "tv" {
			t.Fatalf("ids %v touched the row: %+v (%v)", ids, got, err)
		}
	}
}

// torrent-remove deletes: it needs an explicit choice, not "all" nor "whatever
// moved in the last minute".
func TestIDs_RemoveNeedsExplicitIDs(t *testing.T) {
	f := newRemoveFixture(t)
	d := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a')})
	for _, ids := range []interface{}{nil, "recently-active"} {
		if resp := f.removeAs(sysIdent, ids); resp.Result == "success" {
			t.Errorf("ids %v accepted", ids)
		}
	}
	if resp := f.h.dispatch(rpcRequest{Method: "torrent-set-location", Arguments: map[string]interface{}{"location": f.dl}}, sysIdent); resp.Result == "success" {
		t.Error("torrent-set-location accepted without ids")
	}
	if !f.hasRow(d.ID) {
		t.Error("row removed")
	}
}

// What Sonarr and Radarr send: hash strings, over HTTP, in both dialects.
func TestIDs_RemoveByHashOverHTTP(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	for _, body := range []string{
		`{"method":"torrent-remove","arguments":{"ids":[%q],"delete-local-data":true}}`,
		`{"jsonrpc":"2.0","id":1,"method":"torrent_remove","params":{"ids":[%q],"delete_local_data":true}}`,
	} {
		f := newRemoveFixture(t)
		router := gin.New()
		f.h.RegisterRoutes(router)
		e1, e2, other := f.file("Pack/e1.mkv"), f.file("Pack/e2.mkv"), f.file("Other/x.mkv")
		hash := f.torrent("Pack", "e1.mkv", "e2.mkv")
		a := f.row(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: 0, FilePath: e1, Source: downloads.SourceArr})
		b := f.row(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: 1, FilePath: e2, Source: downloads.SourceArr})
		c := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('b'), FileIndex: 0, FilePath: other, Source: downloads.SourceArr})

		w := rpcPost(t, router, "", fmt.Sprintf(body, strings.ToUpper(hash)))
		if w.Code != 200 {
			t.Fatalf("HTTP %d: %s", w.Code, w.Body)
		}
		if f.hasRow(a.ID) || f.hasRow(b.ID) || !f.hasRow(c.ID) {
			t.Error("want exactly the rows of the named torrent removed")
		}
		f.wantGone(e1, e2)
		f.wantKept(other)
	}
}

// A user naming a shared hash removes only their own row and nobody's data.
func TestIDs_HashRemovalKeepsOtherUsers(t *testing.T) {
	for _, admin := range []bool{false, true} {
		t.Run(fmt.Sprintf("admin=%v", admin), func(t *testing.T) { // a clean table each
			f := newRemoveFixture(t)
			file := f.file("Film/film.mkv")
			mine := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: 0, FilePath: file, Source: downloads.SourceArr})
			theirs := f.row(downloads.Download{UserID: 2, InfoHash: hashOf('a'), FileIndex: 0, FilePath: file, Source: downloads.SourceArr})
			if resp := f.removeAs(rpcIdentity{userID: 1, admin: admin}, []interface{}{hashOf('a')}); resp.Result != "success" {
				t.Fatal(resp.Result)
			}
			if f.hasRow(mine.ID) || !f.hasRow(theirs.ID) {
				t.Error("wrong rows removed")
			}
			f.wantKept(file)
		})
	}
}

func TestIDs_RecentlyActive(t *testing.T) {
	f := newRemoveFixture(t)
	row := func(c byte) *downloads.Download {
		return f.row(downloads.Download{UserID: 1, InfoHash: hashOf(c), FileIndex: 0})
	}
	a, b := row('a'), row('b')
	for _, name := range []string{"recently-active", "recently_active"} {
		if got := f.got(sysIdent, map[string]interface{}{"ids": name}); !slices.Equal(got, []int{a.ID, b.ID}) {
			t.Errorf("%s → %v, want the rows just completed", name, got)
		}
	}
	// Only the bare string is the keyword.
	if got := f.got(sysIdent, map[string]interface{}{"ids": []interface{}{"recently-active"}}); len(got) != 0 {
		t.Errorf("keyword inside a list → %v, want none", got)
	}
}

func TestRecentlyActive(t *testing.T) {
	now := time.Now()
	old, fresh := now.Add(-time.Hour), now.Add(-10*time.Second)
	h := NewHandler(nil, nil, nil, "", "", "", nil)
	base := downloads.Download{InfoHash: hashOf('a'), CreatedAt: old, StartedAt: &old, CompletedAt: &old, Status: downloads.StatusCompleted}
	cases := map[string]struct {
		change func(*downloads.Download)
		want   bool
	}{
		"idle":        {func(*downloads.Download) {}, false},
		"paused":      {func(d *downloads.Download) { d.Status = downloads.StatusPaused }, false},
		"downloading": {func(d *downloads.Download) { d.Status = downloads.StatusDownloading }, true},
		"moving":      {func(d *downloads.Download) { d.Status = downloads.StatusMoving }, true},
		"just added":  {func(d *downloads.Download) { d.CreatedAt = fresh }, true},
		"just began":  {func(d *downloads.Download) { d.StartedAt = &fresh }, true},
		"resumed":     {func(d *downloads.Download) { d.QueuedSince = &fresh }, true},
		"stopped":     {func(d *downloads.Download) { d.SeedStoppedAt = &fresh }, true},
		"archived":    {func(d *downloads.Download) { d.ArchivedAt = &fresh }, true},
		"just done":   {func(d *downloads.Download) { d.CompletedAt = &fresh }, true},
	}
	for name, tc := range cases {
		d := base
		tc.change(&d)
		if got := h.recentlyActive(d, now); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
	h.streamer = streamer.NewForTesting()
	if h.recentlyActive(base, now) {
		t.Error("a torrent not in the client transfers nothing")
	}
	base.InfoHash = "not-hex"
	if h.recentlyActive(base, now) {
		t.Error("an invalid hash transfers nothing")
	}
}

// A list that cannot be read is an error, not an empty selection.
func TestIDs_StoreErrorIsReported(t *testing.T) {
	st, err := downloads.New(dbtest.NewFailRowsDB(t, nil, errors.New("connection lost")).DB)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(st, nil, nil, "/data", "/data", "", nil)
	args := map[string]interface{}{"ids": []interface{}{float64(1)}, "location": "/data"}
	for _, method := range []string{"torrent-get", "torrent-set", "torrent-stop", "torrent-remove", "torrent-set-location"} {
		if resp := h.dispatch(rpcRequest{Method: method, Arguments: args}, sysIdent); !strings.Contains(resp.Result, "connection lost") {
			t.Errorf("%s: result %q", method, resp.Result)
		}
	}
}

// What an *arr removes by hash is what an *arr added: not the same torrent
// downloaded by hand, nor a row archived or kept seeding.
func TestIDs_RemoveByHashTakesOnlyArrRows(t *testing.T) {
	f := newRemoveFixture(t)
	ctx := context.Background()
	hash := f.torrent("Pack", "e0.mkv", "e1.mkv", "e2.mkv", "e3.mkv")
	file := func(i int, source string) *downloads.Download {
		return f.row(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: i, Source: source, FilePath: f.file(fmt.Sprintf("Pack/e%d.mkv", i))})
	}
	arr, manual, archived := file(0, downloads.SourceArr), file(1, ""), file(2, downloads.SourceArr)
	seed, err := f.st.CreateSeedingFromFile(ctx, downloads.Download{UserID: 1, InfoHash: hashOf('b'), Magnet: "m", FilePath: f.file("drive.mkv")})
	if err != nil {
		t.Fatal(err)
	}
	alone := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('c'), FilePath: f.file("alone.mkv")})
	seedAfter := file(3, downloads.SourceArr)
	f.exec(fmt.Sprintf(`UPDATE downloads SET seed_after = true WHERE id = %d`, seedAfter.ID),
		fmt.Sprintf(`UPDATE downloads SET source = '%s' WHERE id = %d`, downloads.SourceArr, seed.ID))
	if _, err := f.st.SetArchivedScoped(ctx, 1, archived.ID, false, true); err != nil {
		t.Fatal(err)
	}

	// The second round finds no *arr row left, which is no reason to take others.
	for range 2 {
		if resp := f.removeAs(sysIdent, []interface{}{hash, hashOf('b'), hashOf('c')}); resp.Result != "success" {
			t.Fatal(resp.Result)
		}
		if f.hasRow(arr.ID) {
			t.Error("the *arr row is still there")
		}
		f.wantGone(arr.FilePath)
		for _, d := range []*downloads.Download{manual, archived, seed, alone, seedAfter} {
			if !f.hasRow(d.ID) {
				t.Errorf("row %d (%s) removed", d.ID, d.FilePath)
			}
			f.wantKept(d.FilePath)
		}
	}

	f.remove(manual.ID, archived.ID, seed.ID) // by number: any row
	if f.hasRow(manual.ID) || f.hasRow(archived.ID) || f.hasRow(seed.ID) {
		t.Error("a number names its row whatever it is")
	}
}

// torrent-add answers with the user's own finished download as a duplicate; the
// *arr removing it later must not delete it.
func TestIDs_AddOverAManualDownloadThenRemove(t *testing.T) {
	f := newRemoveFixture(t)
	alice := rpcIdentity{userID: 1}
	hash := f.torrent("Pack", "e1.mkv")
	file := f.file("alice/Pack/e1.mkv")
	d := f.row(downloads.Download{UserID: 1, InfoHash: hash, FileIndex: whole, FilePath: filepath.Dir(file), Name: "Pack"})
	f.call("torrent-add", alice, map[string]interface{}{"filename": "magnet:?xt=urn:btih:" + hash, "download-dir": f.dl})
	if resp := f.removeAs(alice, []interface{}{hash}); resp.Result != "success" {
		t.Fatal(resp.Result)
	}
	if !f.hasRow(d.ID) {
		t.Error("the user's own row was removed")
	}
	f.wantKept(file)
}

// The usual life of an *arr download: added, imported as a hard link, removed by
// the hash in upper case.
func TestIDs_ArrAddImportRemove(t *testing.T) {
	f := newRemoveFixture(t)
	ctx, alice := context.Background(), rpcIdentity{userID: 1}
	hash := f.torrent("Show.S01", "e1.mkv", "sub/e2.mkv")
	ids := []interface{}{strings.ToUpper(hash)}
	f.call("torrent-add", alice, map[string]interface{}{"filename": "magnet:?xt=urn:btih:" + hash, "download-dir": filepath.Join(f.dl, "tv")})
	f.call("torrent-set", alice, map[string]interface{}{"ids": ids, "seedRatioLimit": 1.0})
	rows, err := f.st.ListAll(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows %+v (%v)", rows, err)
	}
	dest := filepath.Join(f.dl, "alice/tv/Show.S01")
	e1, e2 := f.file("alice/tv/Show.S01/e1.mkv"), f.file("alice/tv/Show.S01/sub/e2.mkv")
	if err := errors.Join(
		f.st.SetCompletionDest(ctx, 1, rows[0].ID, dest), f.st.SetFilePath(ctx, 1, rows[0].ID, dest),
		f.st.SetStatus(ctx, 1, rows[0].ID, downloads.StatusCompleted),
	); err != nil {
		t.Fatal(err)
	}
	imported := filepath.Join(f.shared, "imported.mkv")
	if err := os.Link(e1, imported); err != nil {
		t.Fatal(err)
	}
	f.call("torrent-remove", alice, map[string]interface{}{"ids": ids, "delete-local-data": true})
	f.wantGone(e1, e2, dest)
	f.wantKept(imported, filepath.Dir(dest))
}
