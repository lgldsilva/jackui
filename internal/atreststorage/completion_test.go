package atreststorage

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/atrest"
)

// The completion store is shared and keyed by info hash only. A verdict that
// another storage recorded (a plaintext download of the same torrent) must not
// make the adapter report pieces it never wrote as complete.
func TestCompletionIgnoresAStaleVerdictWithoutContainers(t *testing.T) {
	dir := t.TempDir()
	info, _ := testInfo(t)
	completion := storage.NewMapPieceCompletion()
	hash := metainfo.Hash{0x31}
	for i := 0; i < info.NumPieces(); i++ {
		if err := completion.Set(metainfo.PieceKey{InfoHash: hash, Index: i}, g.Some(true)); err != nil {
			t.Fatal(err)
		}
	}
	cl, err := NewClient(Spec{BaseDir: dir, ScopeKey: bytes.Repeat([]byte{3}, atrest.KeySize), Completion: completion})
	if err != nil {
		t.Fatal(err)
	}
	tw := openEngine(t, cl, info, hash)
	defer tw.Close()
	for i := 0; i < info.NumPieces(); i++ {
		if c := tw.Piece(info.Piece(i)).Completion(); c.Complete {
			t.Fatalf("piece %d reported complete with no container on disk", i)
		}
	}
}

// A container that exists but whose units for the piece were never sealed
// (a partial earlier run, then a stale verdict) is not complete either.
func TestCompletionIgnoresAStaleVerdictOverUnsealedUnits(t *testing.T) {
	dir := t.TempDir()
	info, plain := testInfo(t)
	completion := storage.NewMapPieceCompletion()
	hash := metainfo.Hash{0x32}
	cl, err := NewClient(Spec{BaseDir: dir, ScopeKey: bytes.Repeat([]byte{3}, atrest.KeySize), Completion: completion})
	if err != nil {
		t.Fatal(err)
	}
	tw := openEngine(t, cl, info, hash)
	writePiece(t, tw, info, plain, 0) // a.bin exists, units of piece 1 never sealed
	if err := completion.Set(metainfo.PieceKey{InfoHash: hash, Index: 1}, g.Some(true)); err != nil {
		t.Fatal(err)
	}
	if c := tw.Piece(info.Piece(1)).Completion(); c.Complete {
		t.Fatal("piece over unsealed units reported complete (writer open)")
	}
	_ = tw.Close()

	tw2 := openEngine(t, cl, info, hash)
	defer tw2.Close()
	if c := tw2.Piece(info.Piece(0)).Completion(); !c.Complete {
		t.Fatal("a sealed piece lost its completion after reopen")
	}
	if c := tw2.Piece(info.Piece(1)).Completion(); c.Complete {
		t.Fatal("piece over unsealed units reported complete (reader)")
	}
}

// A container deleted from the mount (or replaced by a damaged one) after the
// piece was marked complete turns the verdict back to incomplete, so the
// engine re-downloads instead of serving a hole.
func TestCompletionDropsWhenTheContainerDisappears(t *testing.T) {
	dir := t.TempDir()
	info, plain := testInfo(t)
	completion := storage.NewMapPieceCompletion()
	key := bytes.Repeat([]byte{5}, atrest.KeySize)
	cl, err := NewClient(Spec{BaseDir: dir, ScopeKey: key, Completion: completion})
	if err != nil {
		t.Fatal(err)
	}
	tw := openEngine(t, cl, info, metainfo.Hash{0x33})
	for i := 0; i < info.NumPieces(); i++ {
		writePiece(t, tw, info, plain, i)
	}
	_ = tw.Close()

	if err := os.Remove(filepath.Join(dir, "Pack", "b.bin")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Pack", "a.bin"), []byte("not a container"), 0o600); err != nil {
		t.Fatal(err)
	}
	tw2 := openEngine(t, cl, info, metainfo.Hash{0x33})
	defer tw2.Close()
	for i := 0; i < info.NumPieces(); i++ {
		if c := tw2.Piece(info.Piece(i)).Completion(); c.Complete {
			t.Fatalf("piece %d complete after its container was removed or damaged", i)
		}
	}
}

func TestUnitHasCiphertext(t *testing.T) {
	zero := bytes.NewReader(make([]byte, atrest.HeaderSize+atrest.UnitCipherSize))
	if unitHasCiphertext(zero, 0, atrest.UnitSize) {
		t.Fatal("a sparse hole read as ciphertext")
	}
	short := bytes.NewReader(make([]byte, 10))
	if unitHasCiphertext(short, 0, atrest.UnitSize) {
		t.Fatal("a short container read as ciphertext")
	}
	sealed := make([]byte, atrest.HeaderSize+atrest.UnitCipherSize)
	sealed[atrest.HeaderSize+3] = 1
	if !unitHasCiphertext(bytes.NewReader(sealed), 0, atrest.UnitSize) {
		t.Fatal("a sealed unit read as a hole")
	}
}
