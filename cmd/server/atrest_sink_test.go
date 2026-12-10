package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/atrest"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/vault"
)

func sinkResolver(t *testing.T) (*atrestStorageResolver, string, string, []byte) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "media")
	plain := filepath.Join(t.TempDir(), "plain")
	for _, d := range []string{root, plain} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	key := bytes.Repeat([]byte{4}, vault.KeySize)
	mounts := []config.ExternalMount{{Name: "Media", Path: root, Encrypt: true}, {Name: "Plain", Path: plain}}
	r := newAtRestStorageResolver(&fakeScopeLookup{key: key}, func() []config.ExternalMount { return mounts })
	return r, root, plain, key
}

func TestResolverSinkSealsCacheFileIntoMount(t *testing.T) {
	r, root, plain, _ := sinkResolver(t)
	if s, err := r.EncryptedSink(plain); err != nil || s != nil {
		t.Fatalf("plaintext mount must have no sink: %v %v", s, err)
	}
	sink, err := r.EncryptedSink(filepath.Join(root, "alice", "Show"))
	if err != nil || sink == nil {
		t.Fatalf("EncryptedSink: %v %v", sink, err)
	}
	cache := filepath.Join(t.TempDir(), "ep1.mkv")
	data := bytes.Repeat([]byte("abc"), 20_000)
	if err := os.WriteFile(cache, data, 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(root, "alice", "Show", "ep1.mkv")
	var got int64
	if err := sink.Seal(context.Background(), cache, dst, func(n int64) { got += n }); err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if got != int64(len(data)) {
		t.Fatalf("progress = %d, want %d", got, len(data))
	}
	if !sink.Sealed(dst) {
		t.Fatal("Sealed false after Seal")
	}
	if sink.Sealed(filepath.Join(root, "alice", "Show", "nope.mkv")) {
		t.Fatal("Sealed true for a missing file")
	}
	if _, err := os.Stat(cache); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("cache copy must be gone")
	}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && (strings.Contains(d.Name(), "alice") || strings.Contains(d.Name(), "Show") || strings.Contains(d.Name(), "ep1")) {
			t.Errorf("plaintext name on the encrypted mount: %s", p)
		}
		return nil
	})
	// The container the seed layout finds is the one just sealed.
	_, _, containers, ok := r.EncryptedSeedLayout(map[int]string{0: dst})
	if !ok || containers[0] == "" {
		t.Fatalf("seed layout cannot find the sealed file: %v %v", containers, ok)
	}
	head := make([]byte, atrest.HeaderSize)
	f, err := os.Open(containers[0])
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.ReadAt(head, 0); err != nil || !atrest.IsEncrypted(head) {
		t.Fatalf("sealed file is not a container: %v", err)
	}
}

func TestResolverSinkRefusesPathsOutsideTheMount(t *testing.T) {
	r, root, _, _ := sinkResolver(t)
	sink, err := r.EncryptedSink(root)
	if err != nil || sink == nil {
		t.Fatalf("EncryptedSink(root): %v %v", sink, err)
	}
	cache := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(cache, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dst := range []string{root, filepath.Join(filepath.Dir(root), "elsewhere", "x")} {
		if err := sink.Seal(context.Background(), cache, dst, nil); err == nil {
			t.Fatalf("Seal accepted %q", dst)
		}
		if sink.Sealed(dst) {
			t.Fatalf("Sealed true for %q", dst)
		}
	}
}

func TestResolverSinkFailsClosedOnLookupError(t *testing.T) {
	root := t.TempDir()
	mounts := []config.ExternalMount{{Name: "Media", Path: root, Encrypt: true}}
	r := newAtRestStorageResolver(&fakeScopeLookup{err: context.DeadlineExceeded}, func() []config.ExternalMount { return mounts })
	if _, err := r.EncryptedSink(root); err == nil {
		t.Fatal("lookup error must fail closed")
	}
}

// Direct-to-destination writes containers piece by piece: one with holes (an
// interrupted download) or sealed under another scope is not "sealed", or the
// in-place finalize would complete a row over zeros.
func TestResolverSinkSealedRefusesHolesAndForeignScope(t *testing.T) {
	r, root, _, key := sinkResolver(t)
	ns, _, _, err := r.NamespaceFor("Media")
	if err != nil {
		t.Fatal(err)
	}
	sink, err := r.EncryptedSink(root)
	if err != nil || sink == nil {
		t.Fatalf("EncryptedSink: %v %v", sink, err)
	}
	writeContainer := func(rel string, scope []byte, fill bool) string {
		t.Helper()
		disk, err := ns.EnsureFile(rel)
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(disk, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		w, err := atrest.Create(f, 3*atrest.UnitSize, scope, nil)
		if err != nil {
			t.Fatal(err)
		}
		if fill {
			if _, err := w.WriteAt(bytes.Repeat([]byte{7}, 3*atrest.UnitSize), 0); err != nil {
				t.Fatal(err)
			}
		} else if _, err := w.WriteAt(bytes.Repeat([]byte{7}, atrest.UnitSize), 0); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(root, rel)
	}
	if full := writeContainer("full.bin", key, true); !sink.Sealed(full) {
		t.Fatal("a fully sealed container was refused")
	}
	if holes := writeContainer("holes.bin", key, false); sink.Sealed(holes) {
		t.Fatal("a container with unsealed units was accepted")
	}
	if foreign := writeContainer("foreign.bin", bytes.Repeat([]byte{8}, vault.KeySize), true); sink.Sealed(foreign) {
		t.Fatal("a container sealed under another scope was accepted")
	}
	if isSealedContainer(filepath.Join(root, "missing"), key) {
		t.Fatal("a missing path was accepted")
	}
	short := filepath.Join(t.TempDir(), "short")
	if err := os.WriteFile(short, []byte("tiny"), 0o600); err != nil {
		t.Fatal(err)
	}
	if isSealedContainer(short, key) {
		t.Fatal("a file shorter than a header was accepted")
	}
	junk := filepath.Join(t.TempDir(), "junk")
	if err := os.WriteFile(junk, make([]byte, atrest.HeaderSize), 0o600); err != nil {
		t.Fatal(err)
	}
	if isSealedContainer(junk, key) {
		t.Fatal("a header-sized zero file was accepted")
	}
}
