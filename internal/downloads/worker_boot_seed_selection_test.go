package downloads

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/streamer"
)

const (
	selectionPack  = "SeedPack"
	selectionPiece = 1 << 14
)

// selectionFixture is a worker over a real, offline torrent client that knows a
// three-file seed-tracker pack (one piece per file). activations counts the
// real EnsureActive calls the worker makes.
type selectionFixture struct {
	store       *Store
	w           *Worker
	s           *streamer.Streamer
	hash        metainfo.Hash
	cache, bulk string
	activations atomic.Int32
}

var selectionFiles = []string{"a.mkv", "b.mkv", "c.mkv"}

func newSelectionFixture(t *testing.T) *selectionFixture {
	t.Helper()
	info := metainfo.Info{Name: selectionPack, PieceLength: selectionPiece}
	for i, name := range selectionFiles {
		h := metainfo.HashBytes(selectionContent(i))
		info.Pieces = append(info.Pieces, h.Bytes()...)
		info.Files = append(info.Files, metainfo.FileInfo{Path: []string{name}, Length: selectionPiece})
	}
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	var raw bytes.Buffer
	if err := (&metainfo.MetaInfo{InfoBytes: ib, Announce: "https://seed.test/announce"}).Write(&raw); err != nil {
		t.Fatal(err)
	}
	f := &selectionFixture{store: newTestStore(t), cache: t.TempDir(), bulk: filepath.Join(t.TempDir(), selectionPack)}
	if f.s, err = streamer.NewOfflineForTesting(f.cache); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.s.Client().Close() })
	hex, _, err := f.s.ImportTorrentBytes(raw.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	f.hash = hashFromHex(t, hex)
	f.s.SetSeedTrackers([]string{"seed.test"})
	f.s.SetFileLayoutResolver(func(h metainfo.Hash, rel []string) map[int]string {
		paths, err := f.store.GetCompletedPathsRel(context.Background(), h.HexString(), rel, -1)
		if err != nil {
			t.Error(err)
		}
		return paths
	})
	f.s.SetSeedSelection(func(h metainfo.Hash) (func(int) bool, error) {
		return f.store.SeededFiles(context.Background(), h.HexString())
	})
	f.w = NewWorker(WorkerConfig{Store: f.store, Streamer: f.s, DataDir: f.cache, Interval: time.Hour})
	activate := f.w.activateSeed
	f.w.activateSeed = func(ctx context.Context, magnet string) error {
		f.activations.Add(1)
		return activate(ctx, magnet)
	}
	return f
}

func selectionContent(i int) []byte { return bytes.Repeat([]byte{byte('a' + i)}, selectionPiece) }

// complete puts files on the bulk disk and records row as finished there.
func (f *selectionFixture) complete(t *testing.T, fileIndex int, path string, onDisk ...int) {
	t.Helper()
	f.completeFor(t, 1, fileIndex, path, onDisk...)
}

func (f *selectionFixture) completeFor(t *testing.T, user, fileIndex int, path string, onDisk ...int) {
	t.Helper()
	ctx := context.Background()
	if err := os.MkdirAll(f.bulk, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, i := range onDisk {
		if err := os.WriteFile(filepath.Join(f.bulk, selectionFiles[i]), selectionContent(i), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d, err := f.store.Create(ctx, Download{UserID: user, InfoHash: f.hash.HexString(), FileIndex: fileIndex,
		FilePath: path, FileSize: selectionPiece, Name: selectionPack, Magnet: magnetBTIH + f.hash.HexString()})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.SetStatus(ctx, user, d.ID, StatusCompleted); err != nil {
		t.Fatal(err)
	}
}

// mark sets a timestamp column on every row of user.
func (f *selectionFixture) mark(t *testing.T, column string, user int) {
	t.Helper()
	if _, err := f.store.db.Exec(`UPDATE downloads SET `+column+`=now() WHERE user_id=?`, user); err != nil {
		t.Fatal(err)
	}
}

// wantSeeding waits for the disk check and asserts that exactly the given files
// are available to peers and that nothing is being downloaded.
func (f *selectionFixture) wantSeeding(t *testing.T, want ...int) {
	t.Helper()
	tor, ok := f.s.Client().Torrent(f.hash)
	if !ok {
		t.Fatal("torrent not loaded")
	}
	var got []int
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		got = completeFiles(tor)
		if slices.Equal(got, want) || time.Now().After(deadline) {
			break
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("files available to peers = %v, want %v", got, want)
	}
	for i, file := range tor.Files() {
		if p := file.Priority(); p != torrent.PiecePriorityNone {
			t.Errorf("file %d priority = %v, want none: a boot seed must not download", i, p)
		}
		// Piece i is file i: also catches a DownloadAll, which only raises pieces.
		if p := tor.PieceState(i).Priority; p != torrent.PiecePriorityNone {
			t.Errorf("piece %d priority = %v, want none", i, p)
		}
	}
	if _, err := os.Stat(filepath.Join(f.cache, selectionPack)); !os.IsNotExist(err) {
		t.Errorf("boot seed wrote to the cache (stat err = %v)", err)
	}
}

func completeFiles(tor *torrent.Torrent) []int {
	out := []int{}
	for i, file := range tor.Files() {
		if file.BytesCompleted() == file.Length() {
			out = append(out, i)
		}
	}
	return out
}

// Booting opens a torrent once, whether it was downloaded as one row or as one
// row per file, and seeds only the files the user selected.
func TestAutoSeedCompletedKeepsTheFileSelection(t *testing.T) {
	cases := map[string]struct {
		setup func(t *testing.T, f *selectionFixture)
		want  []int
	}{
		"whole torrent": {func(t *testing.T, f *selectionFixture) {
			f.complete(t, FileIndexWholeTorrent, f.bulk, 0, 1, 2)
		}, []int{0, 1, 2}},
		"every file as its own row": {func(t *testing.T, f *selectionFixture) {
			for i, name := range selectionFiles {
				f.complete(t, i, filepath.Join(f.bulk, name), i)
			}
		}, []int{0, 1, 2}},
		"some files": {func(t *testing.T, f *selectionFixture) {
			for _, i := range []int{0, 2} {
				f.complete(t, i, filepath.Join(f.bulk, selectionFiles[i]), i)
			}
		}, []int{0, 2}},
		"some files, not the first": {func(t *testing.T, f *selectionFixture) {
			for _, i := range []int{1, 2} {
				f.complete(t, i, filepath.Join(f.bulk, selectionFiles[i]), i)
			}
		}, []int{1, 2}},
		"two users with different files": {func(t *testing.T, f *selectionFixture) {
			f.completeFor(t, 1, 1, filepath.Join(f.bulk, selectionFiles[1]), 1)
			f.completeFor(t, 2, 2, filepath.Join(f.bulk, selectionFiles[2]), 2)
		}, []int{1, 2}},
		"one file stopped, one archived": {func(t *testing.T, f *selectionFixture) {
			for i, name := range selectionFiles {
				f.completeFor(t, i+1, i, filepath.Join(f.bulk, name), i)
			}
			f.mark(t, "seed_stopped_at", 1)
			f.mark(t, "archived_at", 2)
		}, []int{2}},
		"a file one user archived and another seeds": {func(t *testing.T, f *selectionFixture) {
			for user := 1; user <= 2; user++ {
				f.completeFor(t, user, 1, filepath.Join(f.bulk, selectionFiles[1]), 1)
			}
			f.mark(t, "archived_at", 1)
		}, []int{1}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newSelectionFixture(t)
			tc.setup(t, f)

			f.w.autoSeedCompleted()

			f.wantSeeding(t, tc.want...)
			if n := f.activations.Load(); n != 1 {
				t.Errorf("torrent activated %d times, want 1", n)
			}
		})
	}
}

// A file nobody selected stays out of the seed although the cache holds it whole,
// for example because somebody played it.
func TestAutoSeedCompletedLeavesOutCachedFilesNobodySelected(t *testing.T) {
	f := newSelectionFixture(t)
	f.complete(t, 1, filepath.Join(f.bulk, selectionFiles[1]), 1)
	played := filepath.Join(f.cache, selectionPack, selectionFiles[0])
	if err := os.MkdirAll(filepath.Dir(played), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(played, selectionContent(0), 0o600); err != nil {
		t.Fatal(err)
	}

	f.w.autoSeedCompleted()

	tor, ok := f.s.Client().Torrent(f.hash)
	if !ok {
		t.Fatal("torrent not loaded")
	}
	for deadline := time.Now().Add(10 * time.Second); len(completeFiles(tor)) == 0 && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond) // a late hash check would add the cached file
	if got := completeFiles(tor); !slices.Equal(got, []int{1}) {
		t.Fatalf("files available to peers = %v, want [1]", got)
	}
	if got, err := os.ReadFile(played); err != nil || !bytes.Equal(got, selectionContent(0)) {
		t.Fatalf("cached file changed (%v)", err)
	}
}
