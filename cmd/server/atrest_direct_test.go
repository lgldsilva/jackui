package main

import (
	"bytes"
	"context"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/atreststorage"
)

// Direct-to-destination composed the way production composes it: the
// resolver's spec drives the adapter, the finalize's sink accepts what the
// adapter wrote, and the seed layout finds the same containers.
func TestDirectToDestinationComposesWithSinkAndSeedLayout(t *testing.T) {
	r, root, _, _ := sinkResolver(t)
	base := filepath.Join(root, "alice", "Movies")
	enc, err := r.EncryptedStorage(base)
	if err != nil || enc == nil {
		t.Fatalf("EncryptedStorage: %v %v", enc, err)
	}
	cl, err := atreststorage.NewClient(atreststorage.Spec{
		BaseDir: base, ScopeKey: enc.ScopeKey, Layout: enc.Layout, LayoutRoot: enc.Root,
		Completion: storage.NewMapPieceCompletion(),
	})
	if err != nil {
		t.Fatal(err)
	}
	plain := bytes.Repeat([]byte("direct!"), 7000) // 49000 bytes, 3 pieces
	const pieceLen = 16 << 10
	var hashes []byte
	for off := 0; off < len(plain); off += pieceLen {
		end := min(off+pieceLen, len(plain))
		h := metainfo.HashBytes(plain[off:end])
		hashes = append(hashes, h[:]...)
	}
	info := &metainfo.Info{Name: "Heat.mkv", PieceLength: pieceLen, Length: int64(len(plain)), Pieces: hashes}
	tw, err := storage.NewClient(cl).OpenTorrent(context.Background(), info, metainfo.Hash{7})
	if err != nil {
		t.Fatalf("OpenTorrent: %v", err)
	}
	logical := filepath.Join(base, "Heat.mkv", "Heat.mkv")
	sink, err := r.EncryptedSink(filepath.Dir(logical))
	if err != nil || sink == nil {
		t.Fatalf("EncryptedSink: %v %v", sink, err)
	}
	for i := 0; i < info.NumPieces(); i++ {
		p := info.Piece(i)
		if sink.Sealed(logical) {
			t.Fatalf("sink accepted a partial download before piece %d", i)
		}
		if _, err := tw.Piece(p).WriteAt(plain[p.Offset():p.Offset()+p.Length()], 0); err != nil {
			t.Fatal(err)
		}
		if err := tw.Piece(p).MarkComplete(); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if !sink.Sealed(logical) {
		t.Fatal("finalize sink does not see the adapter's container")
	}
	seedRoot, _, containers, ok := r.EncryptedSeedLayout(map[int]string{0: logical})
	if !ok || seedRoot != root || containers[0] == "" {
		t.Fatalf("seed layout = %q %v %v", seedRoot, containers, ok)
	}
	assertNoPlaintextNames(t, root, "alice", "Movies", "Heat")
}

// assertNoPlaintextNames fails when any entry name under root contains one of
// the plaintext segments.
func assertNoPlaintextNames(t *testing.T, root string, words ...string) {
	t.Helper()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		for _, w := range words {
			if strings.Contains(d.Name(), w) {
				t.Errorf("plaintext name on the encrypted mount: %s", p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
