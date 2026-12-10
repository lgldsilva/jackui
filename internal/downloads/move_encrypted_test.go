package downloads

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// fakeSink stands in for the at-rest namespace: Seal "encrypts" by moving the
// cache file into a hidden store keyed by the logical destination, so nothing
// ever appears under the plaintext destination path.
type fakeSink struct {
	mu     sync.Mutex
	store  string
	sealed map[string]int64 // logical dst -> size
	err    error
}

func newFakeSink(t *testing.T) *fakeSink {
	return &fakeSink{store: t.TempDir(), sealed: map[string]int64{}}
}

func (f *fakeSink) Seal(_ context.Context, src, dst string, onBytes func(int64)) error {
	if f.err != nil {
		return f.err
	}
	st, err := os.Stat(src)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	hidden := filepath.Join(f.store, strings.ReplaceAll(dst, string(os.PathSeparator), "_"))
	if err := os.Rename(src, hidden); err != nil {
		return err
	}
	f.sealed[dst] = st.Size()
	if onBytes != nil {
		onBytes(st.Size())
	}
	return nil
}

func (f *fakeSink) Sealed(dst string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.sealed[dst]
	return ok
}

// fakeEncResolver marks everything under root as an encrypted mount. Like the
// real resolver, one lookup backs both the storage and the sink, so sinkErr
// fails both; noStorage simulates an inconsistent wiring.
type fakeEncResolver struct {
	root      string
	sink      *fakeSink
	sinkErr   error
	noStorage bool
}

func (r *fakeEncResolver) under(p string) bool {
	return r.root != "" && (p == r.root || strings.HasPrefix(p, r.root+string(os.PathSeparator)))
}

func (r *fakeEncResolver) EncryptedStorage(base string) (*streamer.EncryptedDownloadStorage, error) {
	if r.sinkErr != nil {
		return nil, r.sinkErr
	}
	if r.noStorage || !r.under(base) {
		return nil, nil
	}
	return &streamer.EncryptedDownloadStorage{ScopeKey: make([]byte, 32)}, nil
}

func (r *fakeEncResolver) EncryptedSink(destDir string) (EncryptedSink, error) {
	if r.sinkErr != nil {
		return nil, r.sinkErr
	}
	if r.under(destDir) {
		return r.sink, nil
	}
	return nil, nil
}

func writeEncCacheFile(t *testing.T, dataDir, rel, body string) string {
	t.Helper()
	p := filepath.Join(dataDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// assertNoPlaintextUnder fails the test if the logical destination tree shows up on
// disk: the encrypted path must never create plaintext names in the mount.
func assertNoPlaintextUnder(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) > 0 {
		t.Fatalf("plaintext entries created in the encrypted mount: %v", entries)
	}
}

func encryptedWorker(t *testing.T) (*Worker, *Store, *fakeSink, string, string) {
	t.Helper()
	store := newTestStore(t)
	dataDir, downloadDir := t.TempDir(), t.TempDir()
	w := NewWorker(WorkerConfig{
		Store: store, Streamer: streamer.NewForTesting(), DataDir: dataDir, DownloadDir: downloadDir,
		ResolveUsername: func(int) string { return "alice" },
	})
	sink := newFakeSink(t)
	w.SetEncryptionResolver(&fakeEncResolver{root: downloadDir, sink: sink})
	return w, store, sink, dataDir, downloadDir
}

func TestEncryptedCompletionSealsSingleFile(t *testing.T) {
	w, store, sink, dataDir, downloadDir := encryptedWorker(t)
	d, err := store.Create(context.Background(), Download{UserID: 1, InfoHash: "h", FileIndex: 0, Magnet: "m", Name: "T"})
	if err != nil {
		t.Fatal(err)
	}
	src := writeEncCacheFile(t, dataDir, "T/f.mkv", "movie bytes")
	dst, err := w.moveCompletedFile(*d, "T/f.mkv", "T", nil)
	if err != nil {
		t.Fatalf("moveCompletedFile: %v", err)
	}
	want := filepath.Join(downloadDir, "alice", "T", "f.mkv")
	if dst != want || !sink.Sealed(want) {
		t.Fatalf("dst=%q sealed=%v, want %q sealed", dst, sink.Sealed(want), want)
	}
	if fileExists(src) {
		t.Fatal("plaintext cache copy must be consumed by the seal")
	}
	assertNoPlaintextUnder(t, downloadDir)
	got, _ := store.Get(context.Background(), 1, d.ID)
	if got.FilePath != want {
		t.Fatalf("file_path = %q, want the logical path %q", got.FilePath, want)
	}
	// A retry after the cache copy is gone trusts the committed container.
	if _, err := w.moveCompletedFile(*d, "T/f.mkv", "T", nil); err != nil {
		t.Fatalf("idempotent retry: %v", err)
	}
	// Nothing in the cache and nothing sealed: a real error.
	if _, err := w.moveCompletedFile(*d, "T/other.mkv", "T", nil); err == nil {
		t.Fatal("missing source accepted")
	}
}

func TestEncryptedCompletionSealsWholeTorrentTree(t *testing.T) {
	w, store, sink, dataDir, downloadDir := encryptedWorker(t)
	d, err := store.Create(context.Background(), Download{UserID: 1, InfoHash: "h2", FileIndex: FileIndexWholeTorrent, Magnet: "m", Name: "Pack"})
	if err != nil {
		t.Fatal(err)
	}
	writeEncCacheFile(t, dataDir, "Pack/a.mkv", "a")
	writeEncCacheFile(t, dataDir, "Pack/sub/b.srt", "b")
	rels := []string{"Pack/a.mkv", "Pack/sub/b.srt", "Pack/.pad/0"}
	dst, err := w.moveCompletedTorrentFiles(*d, "Pack", rels, nil)
	if err != nil {
		t.Fatalf("moveCompletedTorrentFiles: %v", err)
	}
	base := filepath.Join(downloadDir, "alice", "Pack")
	if dst != base {
		t.Fatalf("dst = %q, want %q", dst, base)
	}
	for _, rel := range []string{"a.mkv", filepath.Join("sub", "b.srt")} {
		if !sink.Sealed(filepath.Join(base, rel)) {
			t.Fatalf("%s not sealed", rel)
		}
	}
	assertNoPlaintextUnder(t, downloadDir)
}

func TestEncryptedCompletionUnsafePathRefused(t *testing.T) {
	w, store, _, dataDir, downloadDir := encryptedWorker(t)
	d, err := store.Create(context.Background(), Download{UserID: 1, InfoHash: "h3", FileIndex: FileIndexWholeTorrent, Magnet: "m", Name: "P"})
	if err != nil {
		t.Fatal(err)
	}
	writeEncCacheFile(t, dataDir, "x.mkv", "x")
	if _, err := w.moveCompletedTorrentFiles(*d, "P", []string{"P/../x.mkv"}, nil); err == nil {
		t.Fatal("traversal accepted")
	}
	assertNoPlaintextUnder(t, downloadDir)
}

func TestEncryptedCompletionSealErrorKeepsSource(t *testing.T) {
	w, store, sink, dataDir, downloadDir := encryptedWorker(t)
	sink.err = errors.New("disk full")
	d, err := store.Create(context.Background(), Download{UserID: 1, InfoHash: "h4", FileIndex: 0, Magnet: "m", Name: "T"})
	if err != nil {
		t.Fatal(err)
	}
	src := writeEncCacheFile(t, dataDir, "T/f.mkv", "movie")
	if _, err := w.moveCompletedFile(*d, "T/f.mkv", "T", nil); err == nil {
		t.Fatal("seal error swallowed")
	}
	if !fileExists(src) {
		t.Fatal("source must survive a failed seal")
	}
	assertNoPlaintextUnder(t, downloadDir)
}

func TestEncryptedDestinationSkipsBulkFinalizeAndRename(t *testing.T) {
	w, store, _, _, downloadDir := encryptedWorker(t)
	d, err := store.Create(context.Background(), Download{UserID: 1, InfoHash: "h5", FileIndex: 0, Magnet: "m", Name: "T"})
	if err != nil {
		t.Fatal(err)
	}
	logical := filepath.Join(downloadDir, "alice", "T", "f.mkv")
	if w.renameAllowed(logical) {
		t.Fatal("AI rename must be skipped on an encrypted destination (it would mkdir plaintext names)")
	}
	if !w.renameAllowed(filepath.Join(t.TempDir(), "plain.mkv")) {
		t.Fatal("plaintext destinations keep the AI rename")
	}
	if _, ok := w.tryFinalizeBulk(*d, "T", []string{"T/f.mkv"}, false); ok {
		t.Fatal("in-place finalize must not accept a file that was never sealed")
	}
}

// Direct-to-destination: the adapter wrote sealed containers, so the in-place
// finalize accepts the row through the sink (the plaintext path never exists)
// and keeps the in-torrent tree for a file picked out of a pack.
func TestEncryptedInPlaceFinalizeThroughTheSink(t *testing.T) {
	w, store, sink, _, downloadDir := encryptedWorker(t)
	d, err := store.Create(context.Background(), Download{UserID: 1, InfoHash: "h7", FileIndex: 0, Magnet: "m", Name: "T"})
	if err != nil {
		t.Fatal(err)
	}
	torrentDir := filepath.Join(downloadDir, "alice", "T")
	want := filepath.Join(torrentDir, "Season 1", "e1.mkv")
	sink.sealed[want] = 10
	dst, ok := w.tryFinalizeBulk(*d, "T", []string{"T/Season 1/e1.mkv"}, false)
	if !ok || dst != want {
		t.Fatalf("finalize = %q, %v; want %q", dst, ok, want)
	}
	got, err := store.Get(context.Background(), 1, d.ID)
	if err != nil || got.FilePath != want {
		t.Fatalf("file_path = %q (%v), want %q", got.FilePath, err, want)
	}
	assertNoPlaintextUnder(t, downloadDir)

	// Whole torrent: every file must be sealed, pads are skipped.
	rels := []string{"T/a.mkv", "T/.pad/0", "T/b/c.srt"}
	sink.sealed[filepath.Join(torrentDir, "a.mkv")] = 1
	if _, ok := w.tryFinalizeBulk(*d, "T", rels, true); ok {
		t.Fatal("whole torrent finalized with a file still unsealed")
	}
	sink.sealed[filepath.Join(torrentDir, "b", "c.srt")] = 1
	if dst, ok := w.tryFinalizeBulk(*d, "T", rels, true); !ok || dst != torrentDir {
		t.Fatalf("whole finalize = %q, %v; want %q", dst, ok, torrentDir)
	}
	if _, ok := w.tryFinalizeBulk(*d, "T", []string{"T/.pad/0"}, true); ok {
		t.Fatal("a torrent of pads only has nothing sealed to finalize")
	}
}

// A sink without an adapter spec means the wiring is inconsistent: the
// download must fail instead of writing plaintext into the mount.
func TestEncryptedDestinationWithoutStorageFailsClosed(t *testing.T) {
	store := newTestStore(t)
	downloadDir := t.TempDir()
	w := NewWorker(WorkerConfig{Store: store, Streamer: streamer.NewForTesting(), DataDir: t.TempDir(), DownloadDir: downloadDir,
		ResolveUsername: func(int) string { return "alice" }})
	w.SetEncryptionResolver(&fakeEncResolver{root: downloadDir, sink: newFakeSink(t), noStorage: true})
	d := Download{UserID: 1, InfoHash: "h8", Magnet: "magnet:?xt=urn:btih:0000000000000000000000000000000000000008", Name: "T"}
	if _, err := w.ensureActive(context.Background(), d, d.Magnet); !errors.Is(err, errEncryptedStorageMissing) {
		t.Fatalf("ensureActive = %v, want errEncryptedStorageMissing", err)
	}
	assertNoPlaintextUnder(t, downloadDir)
}

func TestEncryptedSinkResolverErrorFailsClosed(t *testing.T) {
	store := newTestStore(t)
	w := NewWorker(WorkerConfig{Store: store, Streamer: streamer.NewForTesting(), DataDir: t.TempDir(), DownloadDir: t.TempDir()})
	w.SetEncryptionResolver(&fakeEncResolver{sinkErr: errors.New("vault locked")})
	d := Download{UserID: 1, InfoHash: "h6", Magnet: "magnet:?xt=urn:btih:0000000000000000000000000000000000000006", Name: "T"}
	if _, err := w.ensureActive(context.Background(), d, d.Magnet); err == nil || !strings.Contains(err.Error(), "vault locked") {
		t.Fatalf("ensureActive must fail closed on a resolver error, got %v", err)
	}
	if _, err := w.moveCompletedFile(d, "T/f.mkv", "T", nil); err == nil {
		t.Fatal("completion must fail closed on a resolver error")
	}
}
