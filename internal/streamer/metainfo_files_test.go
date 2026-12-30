package streamer

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

func TestMetainfoLayout(t *testing.T) {
	s := &Streamer{metainfoDir: t.TempDir()}
	mi := tinyMetainfo(t)
	h := mi.HashInfoBytes()
	if _, ok := s.MetainfoLayout(h); ok {
		t.Fatal("no cached metainfo must report !ok")
	}
	if err := s.SaveMetainfo(mi); err != nil {
		t.Fatal(err)
	}
	got, ok := s.MetainfoLayout(h)
	if !ok || got.Name != "movie.mp4" || got.Length != 1024 || len(got.Files) != 1 || got.Files[0] != (MetainfoFile{Path: "movie.mp4", Length: 1024}) {
		t.Fatalf("MetainfoLayout = %+v, %v", got, ok)
	}

	// A cache entry of another torrent, or one that is not a torrent, says nothing.
	other := metainfo.Hash{1}
	if err := os.Rename(s.metainfoPath(h), s.metainfoPath(other)); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.MetainfoLayout(other); ok {
		t.Fatal("metainfo of another hash accepted")
	}
}

func TestActiveUses(t *testing.T) {
	s := NewForTesting()
	s.cfg.DataDir = "/cache"
	tor := newTestTorrent(t)
	name := tor.Name()
	if s.ActiveUses("/cache/" + name) {
		t.Fatal("no torrent is active")
	}
	s.active[tor.InfoHash()] = &entry{t: tor}
	s.markRelocated(tor.InfoHash(), tor, map[int]string{0: "/bulk/a"})
	for path, want := range map[string]bool{
		"/bulk/a": true, "/bulk/b": false, "/cache/" + name: true, "/cache/" + name + "/x": true,
		"/cache/" + name + ".part": true, "/cache/other": false, "/elsewhere/" + name: false,
	} {
		if got := s.ActiveUses(path); got != want {
			t.Errorf("ActiveUses(%q) = %v, want %v", path, got, want)
		}
	}
}

// Regression: a pack written straight to its destination is checked there before any
// row says where it is, and its files looked like nobody's meanwhile.
func TestActiveUses_WrittenInItsDestination(t *testing.T) {
	f := newPackFixture(t)
	s, dir := newRealStreamer(t)
	h := f.cacheMetainfo(t, dir)
	base, alias := t.TempDir(), filepath.Join(t.TempDir(), "alias")
	f.writeUnder(t, filepath.Join(base, "pack"))
	if err := os.Symlink(base, alias); err != nil {
		t.Fatal(err)
	}
	spec := DownloadStorageSpec{BaseDir: base, Sanitize: strings.ToLower}
	if _, err := s.EnsureActiveForDownload(t.Context(), packMagnet(h), spec); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{
		filepath.Join(base, "pack", "sub", "b.srt"):        true,
		filepath.Join(base, "pack", "a.mkv.part"):          true,
		filepath.Join(alias, "pack", "a.mkv"):              true,
		filepath.Join(base, "pack", "other.mkv"):           false,
		filepath.Join(base, "other", "a.mkv"):              false,
		filepath.Join(t.TempDir(), "pack", "sub", "b.srt"): false,
	} {
		if got := s.ActiveUses(path); got != want {
			t.Errorf("ActiveUses(%q) = %v, want %v", path, got, want)
		}
	}
}

// Regression: between the client getting a torrent and its registration nothing told
// that it already checks, and trusts, the files in its destination.
func TestActiveUses_StillBeingOpened(t *testing.T) {
	f := newPackFixture(t)
	s, _ := newRealStreamer(t)
	base, alias := t.TempDir(), filepath.Join(t.TempDir(), "alias")
	f.writeUnder(t, filepath.Join(base, "pack"))
	if err := os.Symlink(base, alias); err != nil {
		t.Fatal(err)
	}
	mine, loose, elsewhere := filepath.Join("pack", "a.mkv"), filepath.Join(base, "a.mkv"), filepath.Join(t.TempDir(), "pack", "a.mkv")
	h := f.mi.HashInfoBytes()
	tor, err := s.resolveMagnet(packMagnet(h), &DownloadStorageSpec{BaseDir: base, Sanitize: strings.ToLower})
	if err != nil {
		t.Fatal(err)
	}
	want := func(path string, may, uses bool) {
		t.Helper()
		if a, b := s.MayOpen(path), s.ActiveUses(path); a != may || b != uses {
			t.Errorf("%q: MayOpen %v, ActiveUses %v, want %v, %v", path, a, b, may, uses)
		}
	}
	want(filepath.Join(base, mine), true, false) // which files it has is not known yet
	want(filepath.Join(alias, mine), true, false)
	want(loose, false, false) // it makes a folder of its own
	want(elsewhere, false, false)
	if err := tor.SetInfoBytes(f.mi.InfoBytes); err != nil {
		t.Fatal(err)
	}
	want(filepath.Join(base, mine), false, true)
	want(filepath.Join(alias, mine), false, true)
	want(filepath.Join(base, "pack", "other.mkv"), false, false)
	s.cancelOpen(tor)
	want(filepath.Join(base, mine), false, false)
}

// One that streams may turn out to have any file of the cache, and one that reads
// finished files elsewhere has those.
func TestActiveUses_StillBeingOpenedElsewhere(t *testing.T) {
	f := newPackFixture(t)
	s, dir := newRealStreamer(t)
	tor, err := s.resolveMagnet(packMagnet(metainfo.Hash{1}), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !s.MayOpen(filepath.Join(dir, "film.mkv")) || s.MayOpen("/elsewhere/film.mkv") {
		t.Error("the cache, and nothing else, is where a stream goes")
	}
	s.cancelOpen(tor)
	if s.MayOpen(filepath.Join(dir, "film.mkv")) {
		t.Error("given up, and still in the way")
	}
	h := f.cacheMetainfo(t, dir)
	layout := f.driveLayout(t, nil, nil)
	s.SetFileLayoutResolver(func(metainfo.Hash, []string) map[int]string { return layout })
	if _, err := s.resolveMagnet(packMagnet(h), nil); err != nil {
		t.Fatal(err)
	}
	if !s.ActiveUses(layout[1]) || s.ActiveUses(layout[1]+"x") {
		t.Error("a file it reads where the download was finished")
	}
}

func TestHoldAdds(t *testing.T) {
	s, err := NewOfflineForTesting(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	release, ok := s.HoldAdds(0)
	if !ok {
		t.Fatal("not held")
	}
	if _, again := s.HoldAdds(20 * time.Millisecond); again {
		t.Error("held twice")
	}
	opened := make(chan error, 1)
	var hash metainfo.Hash
	hash[0] = 1
	go func() {
		_, _, err := s.addSpec(&torrent.TorrentSpec{AddTorrentOpts: torrent.AddTorrentOpts{InfoHash: hash}})
		opened <- err
	}()
	select {
	case <-opened:
		t.Error("a torrent was opened")
	case <-time.After(50 * time.Millisecond):
	}
	if active, _ := s.LiveFiles(hash); active {
		t.Error("active while adds are held")
	}
	release()
	if err := <-opened; err != nil {
		t.Fatal(err)
	}
	if active, _ := s.LiveFiles(hash); !active {
		t.Error("in the client, and not seen")
	}
}

// The engine's word on a torrent's pieces: while it is in the client, and from the
// record of downloads written to their destination.
func TestCompletedPieces(t *testing.T) {
	dir := t.TempDir()
	s, err := NewOfflineForTesting(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	const piece = 1 << 14
	data := append(bytes.Repeat([]byte("a"), piece), bytes.Repeat([]byte("b"), piece)...)
	info := metainfo.Info{Name: "f", Length: 2 * piece, PieceLength: piece}
	if err := info.GeneratePieces(func(metainfo.FileInfo) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }); err != nil {
		t.Fatal(err)
	}
	raw, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	hash := metainfo.HashBytes(raw)
	if got := s.CompletedPieces(hash, 2); got != nil {
		t.Errorf("no record: %v", got)
	}
	data[piece] = 'x' // the second piece is not there yet
	if err := os.WriteFile(filepath.Join(dir, "f"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	tor, _, err := s.addSpec(&torrent.TorrentSpec{AddTorrentOpts: torrent.AddTorrentOpts{InfoHash: hash, InfoBytes: raw}})
	if err != nil {
		t.Fatal(err)
	}
	if err := tor.VerifyDataContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := s.CompletedPieces(hash, 2); !slices.Equal(got, []bool{true, false}) {
		t.Errorf("in the client: %v", got)
	}
	tor.Drop()
	if err := s.MarkCompleteForTesting(hash, 1); err != nil {
		t.Fatal(err)
	}
	if got := s.CompletedPieces(hash, 2); !slices.Equal(got, []bool{false, true}) {
		t.Errorf("recorded: %v", got)
	}
}
