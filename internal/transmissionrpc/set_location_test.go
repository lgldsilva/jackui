package transmissionrpc

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/downloads"
)

// torrent-set-location cannot move data yet, so it must never record a path the
// data is not at — above all the download root, which a later torrent-remove
// with delete-local-data would erase whole.
func TestSetLocation_NeverRewritesFilePath(t *testing.T) {
	f := newRemoveFixture(t)
	file := f.file("alice/Movies/Film/film.mkv")
	d := f.row(downloads.Download{UserID: 1, InfoHash: f.torrent("film.mkv"), FileIndex: 0, FilePath: file, Name: "Film"})
	other := f.file("bob/other.mkv")

	for _, loc := range []string{f.dl, filepath.Join(f.dl, "alice"), filepath.Join(f.dl, "elsewhere")} {
		for _, move := range []bool{true, false} {
			resp := f.h.methodTorrentSetLocation(map[string]interface{}{
				"ids": []interface{}{float64(d.ID)}, "location": loc, "move": move,
			}, sysIdent)
			// f.dl is the download-dir torrent-get reports: "already there".
			if want := loc == f.dl; (resp.Result == "success") != want {
				t.Errorf("location=%q move=%v: result %q, want success=%v", loc, move, resp.Result, want)
			}
			if got, err := f.st.Get(context.Background(), 1, d.ID); err != nil || got.FilePath != file {
				t.Fatalf("location=%q move=%v: file_path = %q (%v), want it untouched", loc, move, got.FilePath, err)
			}
		}
	}

	f.remove(d.ID)
	f.wantGone(file)
	f.wantKept(other, f.dl)
}

// A client may confirm the location a torrent already has.
func TestSetLocation_CurrentLocationSucceeds(t *testing.T) {
	f := newRemoveFixture(t)
	dir := filepath.Dir(f.file("alice/Movies/Pack/e1.mkv"))
	d := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FileIndex: downloads.FileIndexWholeTorrent, FilePath: dir, Name: "Pack"})
	for _, loc := range []string{dir, filepath.Dir(dir), dir + string(os.PathSeparator)} {
		resp := f.h.methodTorrentSetLocation(map[string]interface{}{
			"ids": []interface{}{float64(d.ID)}, "location": loc,
		}, sysIdent)
		if resp.Result != "success" {
			t.Errorf("location %q: %q", loc, resp.Result)
		}
	}
}

// Under auto-promote torrent-get reports a folder of the shared library for an
// *arr download, so that one can be named back; nothing else there can.
func TestSetLocation_ReportedAutoPromoteDir(t *testing.T) {
	f := newRemoveFixture(t)
	f.h.autoPromote = func() bool { return true }
	arr := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('a'), FilePath: f.file("a.mkv"), Category: "tv", Source: downloads.SourceArr})
	own := f.row(downloads.Download{UserID: 1, InfoHash: hashOf('b'), FilePath: f.file("b.mkv"), Category: "tv"})
	tv := filepath.Join(f.shared, "tv")
	for _, c := range []struct {
		id   int
		loc  string
		want string
	}{
		{arr.ID, tv, "success"},
		{arr.ID, f.shared, errLocationOutside},
		{own.ID, tv, errLocationOutside},
		{own.ID + 1, tv, errLocationOutside},
	} {
		resp := f.h.methodTorrentSetLocation(map[string]interface{}{"ids": []interface{}{float64(c.id)}, "location": c.loc}, sysIdent)
		if resp.Result != c.want {
			t.Errorf("row %d, location %q: %q, want %q", c.id, c.loc, resp.Result, c.want)
		}
	}
}
