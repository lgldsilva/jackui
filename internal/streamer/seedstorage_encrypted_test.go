package streamer

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/atrest"
	"github.com/lgldsilva/jackui/internal/atrestfs"
)

type fakeSeedLayout struct {
	root       string
	key        []byte
	containers map[int]string
	ok         bool
	seen       map[int]string
}

func (f *fakeSeedLayout) EncryptedSeedLayout(plain map[int]string) (string, []byte, map[int]string, bool) {
	f.seen = plain
	return f.root, f.key, f.containers, f.ok
}

func TestEncryptedRelocatedStorageSeeds(t *testing.T) {
	s := NewForTesting()
	root := t.TempDir()
	key := make([]byte, atrest.KeySize)
	for i := range key {
		key[i] = byte(i + 5)
	}
	plain := bytes.Repeat([]byte("seed"), 4<<10)
	ns, err := atrestfs.Open(root, key)
	if err != nil {
		t.Fatal(err)
	}
	disk, err := ns.EnsureFile("Movie.mkv")
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(disk)
	if err != nil {
		t.Fatal(err)
	}
	w, err := atrest.Create(f, int64(len(plain)), key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteAt(plain, 0); err != nil {
		t.Fatal(err)
	}
	if err := w.SealRange(0, int64(len(plain))); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	plainAbs := filepath.Join(root, "Movie.mkv") // plaintext path no longer exists
	s.SetFileLayoutResolver(func(metainfo.Hash, []string) map[int]string {
		return map[int]string{0: plainAbs}
	})
	provider := &fakeSeedLayout{root: root, key: key, containers: map[int]string{0: disk}, ok: true}
	s.SetEncryptedSeedLayout(provider)

	ph := metainfo.HashBytes(plain)
	info := metainfo.Info{
		Name:        "Movie.mkv",
		PieceLength: atrest.UnitSize,
		Length:      int64(len(plain)),
		Pieces:      ph[:],
	}
	client := s.relocatedStorage(&info, metainfo.Hash{})
	if client == nil {
		t.Fatal("encrypted relocated storage not selected")
	}
	if provider.seen[0] != plainAbs {
		t.Fatalf("provider received %v, want the raw DB path %q", provider.seen, plainAbs)
	}
	tw, err := storage.NewClient(client).OpenTorrent(context.Background(), &info, metainfo.Hash{})
	if err != nil {
		t.Fatalf("OpenTorrent: %v", err)
	}
	defer tw.Close()
	got := make([]byte, info.Piece(0).Length())
	if _, err := tw.Piece(info.Piece(0)).ReadAt(got, 0); err != nil {
		t.Fatalf("ReadAt: %v", err)
	}
	if !bytes.Equal(got, plain[:len(got)]) {
		t.Fatal("seeded plaintext differs")
	}
}
