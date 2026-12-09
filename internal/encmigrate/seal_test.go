package encmigrate

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sealFixture is a mount root plus a plaintext source OUTSIDE it (the piece
// cache in production).
func sealFixture(t *testing.T, data []byte) (root, src string) {
	t.Helper()
	dir := t.TempDir()
	root = filepath.Join(dir, "Media")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	src = filepath.Join(dir, "cache", "Show", "ep1.mkv")
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return root, src
}

// plaintextNames reports every on-disk name under root that leaks a plaintext
// path component or still holds a staging file.
func plaintextNames(t *testing.T, root string, leaks ...string) []string {
	t.Helper()
	var bad []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return err
		}
		name := d.Name()
		for _, l := range leaks {
			if strings.Contains(name, l) {
				bad = append(bad, p)
			}
		}
		if strings.Contains(name, ".migrating-") {
			bad = append(bad, p)
		}
		return nil
	})
	return bad
}

func TestSealFileMovesCacheIntoEncryptedMount(t *testing.T) {
	data := bytes.Repeat([]byte("frame"), 40_000) // spans many units
	root, src := sealFixture(t, data)
	key := testKey()
	ns := mustNS(t, root, key)

	var reported int64
	n, err := SealFile(context.Background(), ns, key, src, "Downloads/Show/ep1.mkv", func(d int64) { reported += d })
	if err != nil {
		t.Fatalf("SealFile: %v", err)
	}
	if n != int64(len(data)) || reported != int64(len(data)) {
		t.Fatalf("size=%d reported=%d, want %d", n, reported, len(data))
	}
	if _, err := os.Stat(src); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("plaintext cache copy must be gone, stat err=%v", err)
	}
	if got := readDecrypted(t, ns, key, "Downloads/Show/ep1.mkv"); !bytes.Equal(got, data) {
		t.Fatal("decrypted container differs from the source")
	}
	if bad := plaintextNames(t, root, "Downloads", "Show", "ep1"); len(bad) > 0 {
		t.Fatalf("plaintext names or staging leftovers on the mount: %v", bad)
	}
}

func TestSealFileIsIdempotentAfterCrashBeforeSourceRemoval(t *testing.T) {
	data := []byte("already sealed once")
	root, src := sealFixture(t, data)
	key := testKey()
	ns := mustNS(t, root, key)
	if _, err := SealFile(context.Background(), ns, key, src, "a/b.bin", nil); err != nil {
		t.Fatal(err)
	}
	// Crash simulation: the cache copy comes back (removal never happened).
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SealFile(context.Background(), ns, key, src, "a/b.bin", nil); err != nil {
		t.Fatalf("second SealFile: %v", err)
	}
	if _, err := os.Stat(src); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("source should be removed on the idempotent path")
	}
	if got := readDecrypted(t, ns, key, "a/b.bin"); !bytes.Equal(got, data) {
		t.Fatal("container changed on the idempotent path")
	}
}

func TestSealFileReplacesStaleContainer(t *testing.T) {
	root, src := sealFixture(t, []byte("old and shorter"))
	key := testKey()
	ns := mustNS(t, root, key)
	if _, err := SealFile(context.Background(), ns, key, src, "x.bin", nil); err != nil {
		t.Fatal(err)
	}
	fresh := []byte("the complete download, which is longer than before")
	if err := os.WriteFile(src, fresh, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SealFile(context.Background(), ns, key, src, "x.bin", nil); err != nil {
		t.Fatalf("reseal: %v", err)
	}
	if got := readDecrypted(t, ns, key, "x.bin"); !bytes.Equal(got, fresh) {
		t.Fatalf("stale container kept: %q", got)
	}
}

func TestSealFileCanceledLeavesSourceAndNoEntry(t *testing.T) {
	data := bytes.Repeat([]byte{7}, 3*chunkSize)
	root, src := sealFixture(t, data)
	key := testKey()
	ns := mustNS(t, root, key)
	ctx, cancel := context.WithCancel(context.Background())
	_, err := SealFile(ctx, ns, key, src, "big.bin", func(int64) { cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
	if st, serr := os.Stat(src); serr != nil || st.Size() != int64(len(data)) {
		t.Fatalf("source must stay intact: %v", serr)
	}
	if _, rerr := ns.Resolve("big.bin"); rerr == nil {
		t.Fatal("a canceled seal must not publish the name")
	}
	if bad := plaintextNames(t, root, "big"); len(bad) > 0 {
		t.Fatalf("leftovers after cancel: %v", bad)
	}
}

func TestSealFileRejectsBadInput(t *testing.T) {
	root, src := sealFixture(t, []byte("x"))
	key := testKey()
	ns := mustNS(t, root, key)
	if _, err := SealFile(context.Background(), ns, key, src+".missing", "m.bin", nil); err == nil {
		t.Fatal("missing source accepted")
	}
	if _, err := SealFile(context.Background(), nil, key, src, "m.bin", nil); err == nil {
		t.Fatal("nil namespace accepted")
	}
	if _, err := SealFile(context.Background(), ns, key, src, "../escape.bin", nil); err == nil {
		t.Fatal("escaping rel accepted")
	}
	if _, err := SealFile(context.Background(), ns, key, filepath.Dir(src), "d.bin", nil); err == nil {
		t.Fatal("directory source accepted")
	}
}
