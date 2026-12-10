package downloads

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/atrest"
	"github.com/lgldsilva/jackui/internal/atrestfs"
	"github.com/lgldsilva/jackui/internal/encmigrate"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// nsSink is the boot wiring's sink (cmd/server mountSink) over a real name
// namespace, so these tests exercise real containers, staging and index
// entries instead of the fake's hidden store.
type nsSink struct {
	ns   *atrestfs.Namespace
	key  []byte
	root string
}

func (s *nsSink) rel(dst string) string {
	rel, _ := filepath.Rel(s.root, dst)
	return rel
}

func (s *nsSink) Seal(ctx context.Context, src, dst string, onBytes func(int64)) error {
	_, err := encmigrate.SealFile(ctx, s.ns, s.key, src, s.rel(dst), onBytes)
	return err
}

func (s *nsSink) Sealed(dst string) bool {
	_, err := s.decrypt(dst)
	return err == nil
}

func (s *nsSink) PurgePartial(dst string) (bool, error) { return s.ns.RemovePartial(s.rel(dst)) }

func (s *nsSink) PruneEmptyDir(dir string) (bool, error) { return s.ns.RemoveEmptyDir(s.rel(dir)) }

// decrypt reads dst's container back through the namespace.
func (s *nsSink) decrypt(dst string) ([]byte, error) {
	disk, err := s.ns.Resolve(s.rel(dst))
	if err != nil {
		return nil, err
	}
	f, err := os.Open(disk)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw := make([]byte, atrest.HeaderSize)
	if _, err := f.ReadAt(raw, 0); err != nil {
		return nil, err
	}
	hdr, err := atrest.ParseHeader(raw)
	if err != nil {
		return nil, err
	}
	fk, err := atrest.UnwrapFileKey(raw, s.key)
	if err != nil {
		return nil, err
	}
	rs := atrest.NewReadSeeker(f, hdr, fk, nil)
	defer rs.Close()
	return io.ReadAll(rs)
}

// nsResolver routes everything under root to the real namespace sink.
type nsResolver struct{ sink *nsSink }

func (r *nsResolver) EncryptedStorage(string) (*streamer.EncryptedDownloadStorage, error) {
	return &streamer.EncryptedDownloadStorage{ScopeKey: r.sink.key}, nil
}

func (r *nsResolver) EncryptedSink(dst string) (EncryptedSink, error) {
	if dst == r.sink.root || strings.HasPrefix(dst, r.sink.root+string(os.PathSeparator)) {
		return r.sink, nil
	}
	return nil, nil
}

func newNSSink(t *testing.T, root string) *nsSink {
	t.Helper()
	key := bytes.Repeat([]byte{7}, atrest.KeySize)
	ns, err := atrestfs.Open(root, key)
	if err != nil {
		t.Fatal(err)
	}
	return &nsSink{ns: ns, key: key, root: root}
}

// mountNames lists every on-disk name under root.
func mountNames(t *testing.T, root string) []string {
	t.Helper()
	var names []string
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err == nil {
			names = append(names, d.Name())
		}
		return nil
	})
	return names
}

func assertCleanMount(t *testing.T, root string, plaintext ...string) {
	t.Helper()
	for _, n := range mountNames(t, root) {
		if strings.Contains(n, ".migrating-") || atrestfs.IsLeftover(n) {
			t.Fatalf("leftover %q survived", n)
		}
		for _, p := range plaintext {
			if n == p {
				t.Fatalf("plaintext name %q on the encrypted mount", n)
			}
		}
	}
}

// Restart scenario (T033): the process dies mid-seal of a cache-then-move
// completion — a staged container beside the cache copy, the row still
// `moving`. Boot reclaims the staging, the boot rescue re-dispatches the move,
// and the row completes once into a verified container with nothing plaintext
// and nothing staged left on the mount, even if the move runs twice.
func TestEncryptedSealResumesAfterCrashMidSeal(t *testing.T) {
	store := newTestStore(t)
	dataDir, mount := t.TempDir(), t.TempDir()
	sink := newNSSink(t, mount)
	body := bytes.Repeat([]byte("encrypted restart "), 4096)
	d, err := store.Create(context.Background(), Download{UserID: 1, InfoHash: "rs1", FileIndex: 0, Magnet: "m", Name: "T", FileSize: int64(len(body))})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetStatus(context.Background(), 1, d.ID, StatusMoving); err != nil {
		t.Fatal(err)
	}
	src := writeEncCacheFile(t, dataDir, "T/f.mkv", string(body))
	staged, _, _, _, err := sink.ns.StageFile("alice/T/f.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, body[:100], 0o644); err != nil { // half-written
		t.Fatal(err)
	}

	// Boot: reclaim (cmd/server reclaimEncryptedLeftovers), then the worker's
	// boot rescue flips the interrupted move back for re-dispatch.
	if n, err := atrestfs.ReclaimLeftovers(mount); n != 1 || err != nil {
		t.Fatalf("ReclaimLeftovers = %d, %v", n, err)
	}
	tr := transfer.New()
	w := NewWorker(WorkerConfig{Store: store, Streamer: streamer.NewForTesting(), DataDir: dataDir, DownloadDir: mount,
		ResolveUsername: func(int) string { return "alice" }, Tracker: tr})
	w.moveBackoff = time.Millisecond
	w.SetEncryptionResolver(&nsResolver{sink: sink})
	if got, _ := store.Get(context.Background(), 1, d.ID); got.Status != StatusDownloading {
		t.Fatalf("boot rescue left status %q, want downloading", got.Status)
	}

	// The next tick's checkCompletion re-dispatches the move; a duplicate
	// dispatch (stuck-moving sweep) must be a no-op.
	want := filepath.Join(mount, "alice", "T", "f.mkv")
	for i := 0; i < 2; i++ {
		_ = store.SetStatus(context.Background(), 1, d.ID, StatusMoving)
		w.runCompletionMove(*d, "T", []string{"T/f.mkv"}, false, int64(len(body)), tr.Start("T", "download-move", 1, int64(len(body))))
		got, _ := store.Get(context.Background(), 1, d.ID)
		if got.Status != StatusCompleted || got.FilePath != want {
			t.Fatalf("run %d: status=%q file_path=%q, want completed at %q (err %q)", i, got.Status, got.FilePath, want, got.Error)
		}
	}
	plain, err := sink.decrypt(want)
	if err != nil || !bytes.Equal(plain, body) {
		t.Fatalf("container does not verify: %v", err)
	}
	if fileExists(src) {
		t.Fatal("the cache copy must be consumed once the container verifies")
	}
	if entries, _ := sink.ns.List("alice/T"); len(entries) != 1 {
		t.Fatalf("want exactly one container, got %+v", entries)
	}
	assertCleanMount(t, mount, "alice", "T", "f.mkv")
}
