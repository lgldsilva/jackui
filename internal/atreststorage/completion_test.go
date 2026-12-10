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

// The completion store is shared and keyed by info hash. A verdict that a
// plaintext storage recorded for the same torrent must never be read by the
// adapter — not even when a partial earlier run left sealed units at both ends
// of a piece (the end-unit sample alone would accept it) — and the adapter's
// own verdicts must never reach the plaintext key.
func TestCompletionIsNamespacedAwayFromPlaintextVerdicts(t *testing.T) {
	dir := t.TempDir()
	info := &metainfo.Info{Name: "Big", PieceLength: 64 << 10, Length: 64 << 10, Pieces: make([]byte, 20)}
	plain := bytes.Repeat([]byte{0xab}, 64<<10)
	completion := storage.NewMapPieceCompletion()
	hash := metainfo.Hash{0x31}
	raw := metainfo.PieceKey{InfoHash: hash, Index: 0}
	if err := completion.Set(raw, g.Some(true)); err != nil { // plaintext verdict
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte{3}, atrest.KeySize)
	cl, err := NewClient(Spec{BaseDir: dir, ScopeKey: key, Completion: completion})
	if err != nil {
		t.Fatal(err)
	}
	tw := openEngine(t, cl, info, hash)
	pi := tw.Piece(info.Piece(0))
	if c := pi.Completion(); c.Complete {
		t.Fatal("a plaintext verdict was read by the adapter (no container)")
	}
	// First and last unit written (sealed on close), the middle never.
	for _, off := range []int64{0, 48 << 10} {
		if _, err := pi.WriteAt(plain[off:off+atrest.UnitSize], off); err != nil {
			t.Fatal(err)
		}
	}
	_ = tw.Close()
	tw = openEngine(t, cl, info, hash)
	if c := tw.Piece(info.Piece(0)).Completion(); c.Complete {
		t.Fatal("a plaintext verdict made a piece with holes complete")
	}
	_ = tw.Close()

	// The adapter's own verdict goes under its scope key only.
	if err := completion.Set(raw, g.Some(false)); err != nil {
		t.Fatal(err)
	}
	tw = openEngine(t, cl, info, hash)
	defer tw.Close()
	if _, err := tw.Piece(info.Piece(0)).WriteAt(plain, 0); err != nil {
		t.Fatal(err)
	}
	if err := tw.Piece(info.Piece(0)).MarkComplete(); err != nil {
		t.Fatal(err)
	}
	if c, _ := completion.Get(raw); c.Complete {
		t.Fatal("the adapter's verdict leaked to the plaintext key")
	}
	if c, _ := completion.Get(metainfo.PieceKey{InfoHash: completionKey(hash, key), Index: 0}); !c.Complete {
		t.Fatal("the adapter's verdict is missing from its scope key")
	}
	other := completionKey(hash, bytes.Repeat([]byte{4}, atrest.KeySize))
	if other == completionKey(hash, key) || other == hash {
		t.Fatal("completion keys must differ per scope and from the info hash")
	}
}

// A container that exists but whose units for the piece were never sealed
// (a container replaced on the mount under a stored verdict) is not complete.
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
	key := bytes.Repeat([]byte{3}, atrest.KeySize)
	if err := completion.Set(metainfo.PieceKey{InfoHash: completionKey(hash, key), Index: 1}, g.Some(true)); err != nil {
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
// engine never serves a hole. A deleted one is re-downloaded; a damaged one
// fails the writer (OpenWriter refuses it) instead of being overwritten.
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
