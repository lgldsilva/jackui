package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/atrest"
	"github.com/lgldsilva/jackui/internal/atrestfs"
	"github.com/lgldsilva/jackui/internal/atreststorage"
	"github.com/lgldsilva/jackui/internal/config"
)

func TestReclaimEncryptedLeftoversAtBoot(t *testing.T) {
	r, root, plain, _ := sinkResolver(t)
	ns, _, _, err := r.NamespaceFor("Media")
	if err != nil {
		t.Fatal(err)
	}
	staged, _, _, _, err := ns.StageFile("alice/Show/ep1.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("half"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A plaintext mount is never walked, whatever its files are called.
	plainLeftover := filepath.Join(plain, filepath.Base(staged))
	if err := os.WriteFile(plainLeftover, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n := reclaimEncryptedLeftovers(r.mounts()); n != 1 {
		t.Fatalf("reclaimed %d, want 1", n)
	}
	if _, err := os.Lstat(staged); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the staged container survived boot")
	}
	if _, err := os.Lstat(plainLeftover); err != nil {
		t.Fatal("a plaintext mount was touched")
	}
	// An unreadable mount is logged and skipped; boot goes on.
	if os.Geteuid() != 0 {
		if err := os.Chmod(root, 0o000); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chmod(root, 0o755) }()
		if n := reclaimEncryptedLeftovers(r.mounts()); n != 0 {
			t.Fatalf("unreadable mount reclaimed %d", n)
		}
	}
}

func TestMountSinkPurgeKeepsFinishedFilesAndFullDirs(t *testing.T) {
	r, root, _, key := sinkResolver(t)
	sink, err := r.EncryptedSink(root)
	if err != nil || sink == nil {
		t.Fatalf("EncryptedSink: %v", err)
	}
	cache := filepath.Join(t.TempDir(), "ep1.mkv")
	if err := os.WriteFile(cache, bytes.Repeat([]byte("p"), 5000), 0o644); err != nil {
		t.Fatal(err)
	}
	finished := filepath.Join(root, "alice", "Show", "ep1.mkv")
	if err := sink.Seal(context.Background(), cache, finished, nil); err != nil {
		t.Fatal(err)
	}
	// An unfinished container next to it, as the adapter starts one.
	partial := filepath.Join(root, "alice", "Show", "ep2.mkv")
	ns, _, _, _ := r.NamespaceFor("Media")
	disk, err := ns.EnsureFile("alice/Show/ep2.mkv")
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(disk)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := atrest.Create(f, 5000, key, nil); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	purger, ok := sink.(interface {
		PurgePartial(string) (bool, error)
		PruneEmptyDir(string) (bool, error)
	})
	if !ok {
		t.Fatal("mountSink must implement downloads.EncryptedPurger")
	}
	if gone, err := purger.PurgePartial(finished); gone || err != nil || !sink.Sealed(finished) {
		t.Fatalf("a finished container was purged: %v %v", gone, err)
	}
	if gone, err := purger.PurgePartial(partial); !gone || err != nil {
		t.Fatalf("partial: %v %v", gone, err)
	}
	show := filepath.Join(root, "alice", "Show")
	if gone, err := purger.PruneEmptyDir(show); gone || err != nil {
		t.Fatalf("a directory holding a finished file was pruned: %v %v", gone, err)
	}
	if _, err := purger.PurgePartial(root); err == nil {
		t.Fatal("the mount root accepted")
	}
	if _, err := purger.PruneEmptyDir(root); err == nil {
		t.Fatal("the mount root accepted")
	}
}

func TestResolverReplaceablePolicy(t *testing.T) {
	r, _, _, _ := sinkResolver(t)
	if r.replaceable("h", "/x") {
		t.Fatal("no store wired must keep stale containers")
	}
	for _, tc := range []struct {
		held bool
		err  error
		want bool
	}{
		{false, nil, true},
		{true, nil, false},
		{false, errors.New("db down"), false},
	} {
		r.held = func(context.Context, string, string) (bool, error) { return tc.held, tc.err }
		if got := r.replaceable("h", "/x"); got != tc.want {
			t.Errorf("held=%v err=%v: replaceable = %v, want %v", tc.held, tc.err, got, tc.want)
		}
	}
}

// End to end through the resolver's storage spec: an abandoned container at
// the protected name is replaced for an incomplete download and kept when the
// store says another row holds the plaintext path.
func TestEncryptedStorageReplacesStaleContainerOnlyForIncompleteRows(t *testing.T) {
	for _, held := range []bool{false, true} {
		r, root, _, key := sinkResolver(t)
		var asked string
		r.held = func(_ context.Context, h, p string) (bool, error) { asked = h + " " + p; return held, nil }
		base := filepath.Join(root, "alice")
		enc, err := r.EncryptedStorage(base)
		if err != nil || enc == nil || enc.Replaceable == nil {
			t.Fatalf("EncryptedStorage: %v %v", enc, err)
		}
		info := &metainfo.Info{Name: "Solo.bin", PieceLength: atrest.UnitSize, Length: atrest.UnitSize, Pieces: make([]byte, 20)}
		plainPath := filepath.Join(base, "Solo.bin", "Solo.bin")
		disk, err := enc.Layout(plainPath, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(disk, bytes.Repeat([]byte{0x5A}, atrest.HeaderSize), 0o644); err != nil {
			t.Fatal(err)
		}
		cl, err := atreststorage.NewClient(atreststorage.Spec{
			BaseDir: base, ScopeKey: key, Layout: enc.Layout, LayoutRoot: enc.Root, Replaceable: enc.Replaceable,
			Completion: storage.NewMapPieceCompletion(),
		})
		if err != nil {
			t.Fatal(err)
		}
		tw, err := storage.NewClient(cl).OpenTorrent(context.Background(), info, metainfo.Hash{9})
		if err != nil {
			t.Fatal(err)
		}
		_, werr := tw.Piece(info.Piece(0)).WriteAt(make([]byte, 16), 0)
		_ = tw.Close()
		if want := (metainfo.Hash{9}).HexString() + " " + plainPath; asked != want {
			t.Fatalf("policy asked about %q, want %q", asked, plainPath)
		}
		if held != (werr != nil) {
			t.Fatalf("held=%v: write error = %v", held, werr)
		}
	}
}

// Review #7: the reclaim must not depend on the downloads worker starting; it
// runs as soon as the primary's key store is ready.
func TestReclaimRunsAsSoonAsTheVaultIsReady(t *testing.T) {
	media := config.ExternalMount{Name: "Media", Path: t.TempDir(), Encrypt: true}
	deps := vaultDeps(t, testMasterKey(7), media)
	ns, err := atrestfs.Open(media.Path, bytes.Repeat([]byte{3}, atrest.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	staged, _, _, _, err := ns.StageFile("a.bin")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("half"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n := reclaimOnVaultReady(deps); n != 0 {
		t.Fatalf("no key store: reclaimed %d", n)
	}
	// The real boot step: the key store comes up and reclaims right away,
	// with no streamer and no downloads store in deps.
	initVaultStore(deps)
	if deps.vaultStore == nil {
		t.Fatal("initVaultStore left no key store")
	}
	if _, err := os.Lstat(staged); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the leftover survived the key store coming up")
	}
}
