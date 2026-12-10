package downloads

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/atrest"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// purgeRow creates a row of torrent hash whose file and destination dir are
// set like a direct-to-destination init does.
func purgeRow(t *testing.T, store *Store, hash, filePath, dest, status string) Download {
	t.Helper()
	ctx := context.Background()
	// One row per (hash, file): the file index follows the file name.
	d, err := store.Create(ctx, Download{UserID: 1, InfoHash: hash, FileIndex: len(filepath.Base(filePath)), Magnet: "m", Name: "T"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateMetadata(ctx, 1, d.ID, "T", filePath, 10); err != nil {
		t.Fatal(err)
	}
	if dest != "" {
		if err := store.SetCompletionDest(ctx, 1, d.ID, dest); err != nil {
			t.Fatal(err)
		}
	}
	if status != StatusQueued {
		if err := store.SetStatus(ctx, 1, d.ID, status); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.Get(ctx, 1, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	return *got
}

// containerAt writes a container at the logical path: header-only (the way
// the at-rest adapter starts one) or, with full, every unit sealed (a finished
// file: a library item that merely shares the name).
func containerAt(t *testing.T, sink *nsSink, logical string, full bool) {
	t.Helper()
	disk, err := sink.ns.EnsureFile(sink.rel(logical))
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(disk)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w, err := atrest.Create(f, 10, sink.key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if full {
		if _, err := w.WriteAt(make([]byte, 10), 0); err != nil {
			t.Fatal(err)
		}
		if err := w.SealRange(0, 10); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

func sealedAt(t *testing.T, sink *nsSink, logical string) { containerAt(t, sink, logical, false) }

func purgeWorker(t *testing.T) (*Worker, *Store, *nsSink) {
	t.Helper()
	store := newTestStore(t)
	mount := t.TempDir()
	w := NewWorker(WorkerConfig{Store: store, Streamer: streamer.NewForTesting(), DataDir: t.TempDir(), DownloadDir: mount})
	sink := newNSSink(t, mount)
	w.SetEncryptionResolver(&nsResolver{sink: sink})
	w.hashLoaded = func(metainfo.Hash) bool { return false }
	w.cachedFilePaths = func(metainfo.Hash) []string { return nil }
	return w, store, sink
}

// torrentFilesOf makes the worker know torrent "T"'s file list.
func torrentFilesOf(w *Worker, paths ...string) {
	w.cachedFilePaths = func(metainfo.Hash) []string { return paths }
}

func resolves(sink *nsSink, logical string) bool {
	_, err := sink.ns.Resolve(sink.rel(logical))
	return err == nil
}

// Review #3 regression: the purge removes only THIS torrent's unfinished
// containers and the directories they leave empty. An untracked neighbour in
// the name-based torrent dir (another torrent's library file, an upload)
// survives, and so does its directory.
func TestPurgeEncryptedPartialRemovesOnlyThisTorrentsContainers(t *testing.T) {
	w, store, sink := purgeWorker(t)
	dir := filepath.Join(sink.root, "alice", "T")
	a, sub := filepath.Join(dir, "a.bin"), filepath.Join(dir, "Sub", "c.bin")
	neighbour := filepath.Join(dir, "b.bin")
	sealedAt(t, sink, a)
	sealedAt(t, sink, sub)
	sealedAt(t, sink, neighbour)
	torrentFilesOf(w, "T/a.bin", "T/Sub/c.bin", "T/never-started.bin")
	d := purgeRow(t, store, "0000000000000000000000000000000000000001", a, dir, StatusDownloading)
	if _, err := store.DeleteScoped(context.Background(), 1, d.ID, false); err != nil {
		t.Fatal(err)
	}
	w.PurgeEncryptedPartial(d)
	if resolves(sink, a) || resolves(sink, sub) || resolves(sink, filepath.Join(dir, "Sub")) {
		t.Fatal("this torrent's unfinished containers (or their emptied dir) survived")
	}
	if !resolves(sink, neighbour) || !resolves(sink, dir) {
		t.Fatal("an untracked neighbour (or the dir holding it) was removed")
	}
	if entries, _ := sink.ns.List("alice/T"); len(entries) != 1 || entries[0].Name != "b.bin" {
		t.Fatalf("torrent dir lists %+v, want only b.bin", entries)
	}
	assertCleanMount(t, sink.root, "alice", "T", "a.bin", "b.bin", "Sub", "c.bin")
	w.PurgeEncryptedPartial(d) // already gone: quiet
}

// With nothing else left, the emptied torrent dir itself goes, never its parent.
func TestPurgeEncryptedPartialPrunesTheEmptiedTorrentDir(t *testing.T) {
	w, store, sink := purgeWorker(t)
	dir := filepath.Join(sink.root, "alice", "T")
	a := filepath.Join(dir, "a.bin")
	sealedAt(t, sink, a)
	torrentFilesOf(w, "T/a.bin")
	d := purgeRow(t, store, "0000000000000000000000000000000000000008", a, dir, StatusQueued)
	w.PurgeEncryptedPartial(d)
	if resolves(sink, dir) || !resolves(sink, filepath.Join(sink.root, "alice")) {
		t.Fatalf("dir resolves=%v alice resolves=%v; want only alice", resolves(sink, dir), resolves(sink, filepath.Join(sink.root, "alice")))
	}
}

// Review #3: a FULLY sealed container at one of this torrent's paths may be a
// library file (an earlier completed torrent of the same name whose row is
// gone): it stays.
func TestPurgeEncryptedPartialKeepsFullySealedSamePath(t *testing.T) {
	w, store, sink := purgeWorker(t)
	dir := filepath.Join(sink.root, "alice", "T")
	a := filepath.Join(dir, "a.bin")
	containerAt(t, sink, a, true)
	torrentFilesOf(w, "T/a.bin")
	d := purgeRow(t, store, "0000000000000000000000000000000000000009", a, dir, StatusDownloading)
	w.PurgeEncryptedPartial(d)
	if !resolves(sink, a) {
		t.Fatal("a fully sealed container was purged")
	}
}

// Without a cached file list only a single-file row's own file is known.
func TestPurgeEncryptedPartialFallsBackToTheRowsFile(t *testing.T) {
	w, store, sink := purgeWorker(t)
	dir := filepath.Join(sink.root, "alice", "T")
	a, b := filepath.Join(dir, "a.bin"), filepath.Join(dir, "b.bin")
	sealedAt(t, sink, a)
	sealedAt(t, sink, b)
	d := purgeRow(t, store, "000000000000000000000000000000000000000a", a, dir, StatusPaused)
	w.PurgeEncryptedPartial(d)
	if resolves(sink, a) || !resolves(sink, b) {
		t.Fatalf("a resolves=%v b resolves=%v; want only b", resolves(sink, a), resolves(sink, b))
	}
	// A whole-torrent row with no file list has nothing it can prove its own.
	whole := Download{ID: 77, FilePath: dir, CompletionDest: dir, FileIndex: FileIndexWholeTorrent, Status: StatusQueued}
	if got := w.torrentFiles(whole); len(got) != 0 {
		t.Fatalf("whole row without a file list = %v", got)
	}
	// Traversal in an untrusted file list is dropped.
	torrentFilesOf(w, "T/../../escape.bin", "T/ok.bin")
	if got := w.torrentFiles(Download{InfoHash: "000000000000000000000000000000000000000a", Name: "T", CompletionDest: dir, FileIndex: -2}); len(got) != 1 || got[0] != filepath.Join(dir, "ok.bin") {
		t.Fatalf("torrentFiles = %v", got)
	}
}

// Containers stay whenever they may be someone's data.
func TestPurgeEncryptedPartialKeepsSharedOrCompletedData(t *testing.T) {
	const hash = "0000000000000000000000000000000000000002"
	cases := map[string]func(*testing.T, *Worker, *Store, *nsSink, string) Download{
		"completed row": func(t *testing.T, _ *Worker, s *Store, _ *nsSink, a string) Download {
			return purgeRow(t, s, hash, a, filepath.Dir(a), StatusCompleted)
		},
		"moving row": func(t *testing.T, _ *Worker, s *Store, _ *nsSink, a string) Download {
			return purgeRow(t, s, hash, a, filepath.Dir(a), StatusMoving)
		},
		"sibling row of the torrent": func(t *testing.T, _ *Worker, s *Store, _ *nsSink, a string) Download {
			purgeRow(t, s, hash, filepath.Join(filepath.Dir(a), "sibling.bin"), filepath.Dir(a), StatusPaused)
			return purgeRow(t, s, hash, a, filepath.Dir(a), StatusDownloading)
		},
		"same file held by another row": func(t *testing.T, _ *Worker, s *Store, _ *nsSink, a string) Download {
			purgeRow(t, s, "0000000000000000000000000000000000000003", a, "", StatusCompleted)
			return purgeRow(t, s, hash, a, filepath.Dir(a), StatusDownloading)
		},
		"torrent still loaded": func(t *testing.T, w *Worker, s *Store, _ *nsSink, a string) Download {
			w.hashLoaded = func(metainfo.Hash) bool { return true }
			return purgeRow(t, s, hash, a, filepath.Dir(a), StatusDownloading)
		},
		"sink without purge": func(t *testing.T, w *Worker, s *Store, _ *nsSink, a string) Download {
			w.SetEncryptionResolver(&fakeEncResolver{root: filepath.Dir(filepath.Dir(filepath.Dir(a))), sink: newFakeSink(t)})
			return purgeRow(t, s, hash, a, filepath.Dir(a), StatusDownloading)
		},
		"store unavailable": func(t *testing.T, w *Worker, s *Store, _ *nsSink, a string) Download {
			d := purgeRow(t, s, hash, a, filepath.Dir(a), StatusDownloading)
			w.cancelLife()
			return d
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			w, store, sink := purgeWorker(t)
			a := filepath.Join(sink.root, "alice", "T", "a.bin")
			sealedAt(t, sink, a)
			d := setup(t, w, store, sink, a)
			w.PurgeEncryptedPartial(d)
			if !resolves(sink, a) {
				t.Fatal("a container that may still be needed was purged")
			}
		})
	}
}

// Plaintext destinations keep today's behaviour: a row delete touches no file.
func TestPurgeEncryptedPartialLeavesPlaintextAlone(t *testing.T) {
	w, store, _ := purgeWorker(t)
	plain := filepath.Join(t.TempDir(), "T", "a.bin")
	if err := os.MkdirAll(filepath.Dir(plain), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plain, []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := purgeRow(t, store, "0000000000000000000000000000000000000006", plain, filepath.Dir(plain), StatusDownloading)
	w.PurgeEncryptedPartial(d)
	if !fileExists(plain) {
		t.Fatal("a plaintext partial was deleted")
	}
	w.PurgeEncryptedPartial(Download{ID: 99}) // no path at all: nothing to do
}

type failingPurger struct{ fakeSink }

func (*failingPurger) PurgePartial(string) (bool, error) {
	return false, errors.New("read-only file system")
}

func (*failingPurger) PruneEmptyDir(string) (bool, error) { return false, nil }

type failingPurgeResolver struct{ root string }

func (failingPurgeResolver) EncryptedStorage(string) (*streamer.EncryptedDownloadStorage, error) {
	return nil, nil
}

func (r failingPurgeResolver) EncryptedSink(string) (EncryptedSink, error) {
	return &failingPurger{}, nil
}

func TestPurgeEncryptedPartialReportsFailure(t *testing.T) {
	w, store, sink := purgeWorker(t)
	w.SetEncryptionResolver(failingPurgeResolver{root: sink.root})
	a := filepath.Join(sink.root, "alice", "T", "a.bin")
	d := purgeRow(t, store, "0000000000000000000000000000000000000007", a, "", StatusFailed)
	w.PurgeEncryptedPartial(d) // logged, never panics
}

func TestEncryptedPathQueries(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	const hashA, hashB = "h-whole", "h-file"
	whole := purgeRow(t, store, hashA, "/m/alice/T_1", "/m/alice/T_1", StatusCompleted)
	purgeRow(t, store, hashB, "/m/alice/Pack%/x.bin", "/m/alice/Pack%", StatusDownloading)
	for path, want := range map[string]bool{
		"/m/alice/T_1/x.bin": true, "/m/alice/T_1": true, "/m/alice/TX1/x.bin": false,
		"/m/alice/T_10/x.bin": false, "/m/alice/Pack%/x.bin": true, "/m/alice/Pack%/y.bin": false,
	} {
		if got, err := store.OtherRowCovers(ctx, path, -1); err != nil || got != want {
			t.Errorf("OtherRowCovers(%q) = %v, %v; want %v", path, got, err, want)
		}
	}
	if got, _ := store.OtherRowCovers(ctx, "/m/alice/T_1/x.bin", whole.ID); got {
		t.Error("OtherRowCovers counted the excepted row")
	}
	// PathHeld: completed rows hold for everyone; an active row holds only
	// against OTHER torrents.
	for _, tc := range []struct {
		hash, path string
		want       bool
	}{
		{hashB, "/m/alice/T_1/x.bin", true},
		{hashA, "/m/alice/T_1/x.bin", true},
		{hashA, "/m/alice/Pack%/x.bin", true},
		{hashB, "/m/alice/Pack%/x.bin", false},
		{hashA, "/m/alice/Other/x.bin", false},
	} {
		if got, err := store.PathHeld(ctx, tc.hash, tc.path); err != nil || got != tc.want {
			t.Errorf("PathHeld(%s, %q) = %v, %v; want %v", tc.hash, tc.path, got, err, tc.want)
		}
	}
	if got, _ := store.OtherRowForHash(ctx, hashA, whole.ID); got {
		t.Error("OtherRowForHash counted the excepted row")
	}
	if got, _ := store.OtherRowForHash(ctx, hashA, -1); !got {
		t.Error("OtherRowForHash missed the row")
	}
}
