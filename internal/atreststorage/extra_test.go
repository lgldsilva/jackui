package atreststorage

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/atrest"
)

func TestCompletionPersistsInSharedStore(t *testing.T) {
	dir := t.TempDir()
	info, plain := testInfo(t)
	completion := storage.NewMapPieceCompletion()
	spec := Spec{BaseDir: dir, ScopeKey: bytes.Repeat([]byte{4}, atrest.KeySize), Completion: completion}
	cl, err := NewClient(spec)
	if err != nil {
		t.Fatal(err)
	}
	ts, err := cl.OpenTorrent(context.Background(), info, metainfo.Hash{9})
	if err != nil {
		t.Fatal(err)
	}
	p := info.Piece(0)
	if _, err := ts.Piece(p).WriteAt(plain[:p.Length()], p.Offset()); err != nil {
		t.Fatal(err)
	}
	if err := ts.Piece(p).MarkComplete(); err != nil {
		t.Fatal(err)
	}
	_ = ts.Close()
	// A new client with the same store sees the piece as complete: no rehash.
	cl2, err := NewClient(spec)
	if err != nil {
		t.Fatal(err)
	}
	ts2, err := cl2.OpenTorrent(context.Background(), info, metainfo.Hash{9})
	if err != nil {
		t.Fatal(err)
	}
	defer ts2.Close()
	if c := ts2.Piece(p).Completion(); !c.Complete {
		t.Fatal("completion did not persist")
	}
}

func TestReaderRejectsDamagedContainer(t *testing.T) {
	dir := t.TempDir()
	info, plain := testInfo(t)
	cl := newTestClient(t, dir)
	ts, err := cl.OpenTorrent(context.Background(), info, metainfo.Hash{10})
	if err != nil {
		t.Fatal(err)
	}
	p := info.Piece(0)
	if _, err := ts.Piece(p).WriteAt(plain[:p.Length()], p.Offset()); err != nil {
		t.Fatal(err)
	}
	if err := ts.Piece(p).MarkComplete(); err != nil {
		t.Fatal(err)
	}
	_ = ts.Close()
	path := filepath.Join(dir, "Pack", "a.bin")
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte{0xFF}, atrest.HeaderSize+atrest.NonceSize+3); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	ts2, err := cl.OpenTorrent(context.Background(), info, metainfo.Hash{10})
	if err != nil {
		t.Fatal(err)
	}
	defer ts2.Close()
	if _, err := ts2.Piece(p).ReadAt(make([]byte, 16), p.Offset()); !errors.Is(err, atrest.ErrDamage) {
		t.Fatalf("damaged container: %v", err)
	}
}

func TestEmptyFileGetsAContainer(t *testing.T) {
	dir := t.TempDir()
	info := &metainfo.Info{
		Name:        "Empty",
		PieceLength: 16 << 10,
		Pieces:      make([]byte, 20),
		Files: []metainfo.FileInfo{
			{Path: []string{"empty.nfo"}, Length: 0},
			{Path: []string{"real.bin"}, Length: 16 << 10},
		},
	}
	cl := newTestClient(t, dir)
	ts, err := cl.OpenTorrent(context.Background(), info, metainfo.Hash{11})
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()
	raw, err := os.ReadFile(filepath.Join(dir, "Empty", "empty.nfo"))
	if err != nil {
		t.Fatalf("empty file container: %v", err)
	}
	if len(raw) != atrest.HeaderSize || !atrest.IsEncrypted(raw) {
		t.Fatalf("empty container = %d bytes, magic=%v", len(raw), atrest.IsEncrypted(raw))
	}
}

func TestWriterOpenFailureIsReported(t *testing.T) {
	base := t.TempDir()
	blocker := filepath.Join(base, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, plain := testInfo(t)
	cl, err := NewClient(Spec{BaseDir: filepath.Join(blocker, "sub"), ScopeKey: bytes.Repeat([]byte{5}, atrest.KeySize)})
	if err != nil {
		t.Fatal(err)
	}
	ts, err := cl.OpenTorrent(context.Background(), info, metainfo.Hash{12})
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()
	p := info.Piece(0)
	if _, err := ts.Piece(p).WriteAt(plain[:p.Length()], p.Offset()); err == nil {
		t.Fatal("write under a file path succeeded")
	}
}
