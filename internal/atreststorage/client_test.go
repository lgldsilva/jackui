package atreststorage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/atrest"
)

// testInfo builds a two-file torrent: a 40 KiB file and a 20 KiB file, piece
// size 16 KiB (4 pieces, the last one 12 KiB).
func testInfo(t *testing.T) (*metainfo.Info, []byte) {
	t.Helper()
	info := &metainfo.Info{
		Name:        "Pack",
		PieceLength: 16 << 10,
		// NumPieces is derived from the piece hash blob: 4 pieces × 20 bytes.
		Pieces: make([]byte, 4*20),
		Files: []metainfo.FileInfo{
			{Path: []string{"a.bin"}, Length: 40 << 10},
			{Path: []string{"b.bin"}, Length: 20 << 10},
		},
	}
	plain := make([]byte, 60<<10)
	for i := range plain {
		plain[i] = byte(i*7 + i/251)
	}
	return info, plain
}

func newTestClient(t *testing.T, dir string) *Client {
	t.Helper()
	cl, err := NewClient(Spec{
		BaseDir:    dir,
		ScopeKey:   bytes.Repeat([]byte{9}, atrest.KeySize),
		Completion: storage.NewMapPieceCompletion(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return cl
}

func TestClientRoundTripAndResume(t *testing.T) {
	dir := t.TempDir()
	info, plain := testInfo(t)
	cl := newTestClient(t, dir)
	torrentStorage, err := cl.OpenTorrent(context.Background(), info, metainfo.Hash{1})
	if err != nil {
		t.Fatalf("OpenTorrent: %v", err)
	}
	for i := 0; i < info.NumPieces(); i++ {
		p := info.Piece(i)
		pi := torrentStorage.Piece(p)
		data := plain[p.Offset() : p.Offset()+p.Length()]
		if _, err := pi.WriteAt(data, p.Offset()); err != nil {
			t.Fatalf("piece %d WriteAt: %v", i, err)
		}
		if err := pi.MarkComplete(); err != nil {
			t.Fatalf("piece %d MarkComplete: %v", i, err)
		}
		if c := pi.Completion(); !c.Complete || c.Err != nil {
			t.Fatalf("piece %d completion = %+v", i, c)
		}
	}
	// Read back through the storage view (the seeding/hash-check path).
	for i := 0; i < info.NumPieces(); i++ {
		p := info.Piece(i)
		got := make([]byte, p.Length())
		if _, err := torrentStorage.Piece(p).ReadAt(got, p.Offset()); err != nil {
			t.Fatalf("piece %d ReadAt: %v", i, err)
		}
		if !bytes.Equal(got, plain[p.Offset():p.Offset()+p.Length()]) {
			t.Fatalf("piece %d differs", i)
		}
	}
	// The volume holds ciphertext, not the media: the first bytes of each file
	// must not equal the plaintext they store.
	for i, rel := range []string{"a.bin", "b.bin"} {
		raw, err := os.ReadFile(filepath.Join(dir, "Pack", rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if !atrest.IsEncrypted(raw) {
			t.Fatalf("%s is not a container", rel)
		}
		if i == 0 && bytes.Contains(raw[:atrest.HeaderSize], plain[:256]) {
			t.Fatal("plaintext leaked into the container")
		}
		wantSize := int64(40 << 10)
		if i == 1 {
			wantSize = 20 << 10
		}
		if len(raw) != int(atrest.CiphertextSize(wantSize, atrest.UnitSize)) {
			t.Fatalf("%s size = %d, want %d", rel, len(raw), atrest.CiphertextSize(wantSize, atrest.UnitSize))
		}
	}
	if err := torrentStorage.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Resume: a fresh client over the same directory keeps the piece state and
	// serves the same plaintext.
	cl2, err := NewClient(Spec{
		BaseDir:    dir,
		ScopeKey:   bytes.Repeat([]byte{9}, atrest.KeySize),
		Completion: storage.NewMapPieceCompletion(),
	})
	if err != nil {
		t.Fatal(err)
	}
	torrentStorage2, err := cl2.OpenTorrent(context.Background(), info, metainfo.Hash{1})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer torrentStorage2.Close()
	for i := 0; i < info.NumPieces(); i++ {
		if c := torrentStorage2.Piece(info.Piece(i)).Completion(); c.Complete {
			t.Fatalf("fresh completion store reported piece %d complete without rehash", i)
		}
	}
	p := info.Piece(0)
	got := make([]byte, p.Length())
	if _, err := torrentStorage2.Piece(p).ReadAt(got, p.Offset()); err != nil {
		t.Fatalf("resume ReadAt: %v", err)
	}
	if !bytes.Equal(got, plain[:p.Length()]) {
		t.Fatal("resume read differs")
	}
}

func TestMarkCompleteRefusesMissingBytes(t *testing.T) {
	dir := t.TempDir()
	info, plain := testInfo(t)
	cl := newTestClient(t, dir)
	ts, err := cl.OpenTorrent(context.Background(), info, metainfo.Hash{2})
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()
	p := info.Piece(0)
	// Write only half of the piece, then try to mark it complete: a partially
	// written unit must never be recorded as complete data.
	pi := ts.Piece(p)
	half := atrest.UnitSize / 2
	if _, err := pi.WriteAt(plain[:half], p.Offset()); err != nil {
		t.Fatal(err)
	}
	err = pi.MarkComplete()
	if !errors.Is(err, atrest.ErrIncomplete) {
		t.Fatalf("MarkComplete = %v, want ErrIncomplete", err)
	}
	if c := pi.Completion(); c.Complete {
		t.Fatal("incomplete piece recorded as complete")
	}
}

func TestNewClientValidation(t *testing.T) {
	if _, err := NewClient(Spec{BaseDir: t.TempDir(), ScopeKey: []byte{1}}); !errors.Is(err, ErrScopeKey) {
		t.Fatalf("short scope key: %v", err)
	}
	// Defaults: torrent dir = base/name, file path = the anacrolix default.
	info, _ := testInfo(t)
	cl, err := NewClient(Spec{BaseDir: t.TempDir(), ScopeKey: bytes.Repeat([]byte{1}, atrest.KeySize)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.OpenTorrent(context.Background(), info, metainfo.Hash{3}); err != nil {
		t.Fatalf("defaults: %v", err)
	}
}

func TestOpenTorrentRejectsEscapingPaths(t *testing.T) {
	info, _ := testInfo(t)
	cl, err := NewClient(Spec{
		BaseDir:  t.TempDir(),
		ScopeKey: bytes.Repeat([]byte{1}, atrest.KeySize),
		FilePath: func(o storage.FilePathMakerOpts) string {
			if o.File.Length == 40<<10 {
				return "../../escape.bin"
			}
			return string(o.File.Path[0])
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.OpenTorrent(context.Background(), info, metainfo.Hash{4}); !errors.Is(err, ErrLayout) {
		t.Fatalf("escaping path: %v", err)
	}
}

func TestSizeMismatchFailsClosed(t *testing.T) {
	dir := t.TempDir()
	info, plain := testInfo(t)
	cl := newTestClient(t, dir)
	ts, err := cl.OpenTorrent(context.Background(), info, metainfo.Hash{5})
	if err != nil {
		t.Fatal(err)
	}
	p := info.Piece(0)
	pi := ts.Piece(p)
	if _, err := pi.WriteAt(plain[:p.Length()], p.Offset()); err != nil {
		t.Fatal(err)
	}
	if err := pi.MarkComplete(); err != nil {
		t.Fatal(err)
	}
	_ = ts.Close()
	// Replace the file with a container of another size: the reader must refuse
	// instead of serving truncated content.
	path := filepath.Join(dir, "Pack", "a.bin")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := atrest.Create(f, 1234, bytes.Repeat([]byte{9}, atrest.KeySize), nil); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	ts2, err := cl.OpenTorrent(context.Background(), info, metainfo.Hash{5})
	if err != nil {
		t.Fatal(err)
	}
	defer ts2.Close()
	if _, err := ts2.Piece(info.Piece(0)).ReadAt(make([]byte, 16), 0); !errors.Is(err, ErrSizeMismatch) {
		t.Fatalf("size mismatch: %v", err)
	}
}

func TestReadBeforeAnyWriteIsEOF(t *testing.T) {
	dir := t.TempDir()
	info, _ := testInfo(t)
	cl := newTestClient(t, dir)
	ts, err := cl.OpenTorrent(context.Background(), info, metainfo.Hash{6})
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()
	if _, err := ts.Piece(info.Piece(3)).ReadAt(make([]byte, 8), 48<<10); !errors.Is(err, io.EOF) {
		t.Fatalf("read before write: %v", err)
	}
}

func TestCloseWritersKeepsReads(t *testing.T) {
	dir := t.TempDir()
	info, plain := testInfo(t)
	cl := newTestClient(t, dir)
	ts, err := cl.OpenTorrent(context.Background(), info, metainfo.Hash{7})
	if err != nil {
		t.Fatal(err)
	}
	p := info.Piece(0)
	pi := ts.Piece(p)
	if _, err := pi.WriteAt(plain[:p.Length()], p.Offset()); err != nil {
		t.Fatal(err)
	}
	if err := pi.MarkComplete(); err != nil {
		t.Fatal(err)
	}
	if err := ts.CloseWriters(); err != nil {
		t.Fatalf("CloseWriters: %v", err)
	}
	got := make([]byte, p.Length())
	if _, err := ts.Piece(p).ReadAt(got, p.Offset()); err != nil {
		t.Fatalf("read after CloseWriters: %v", err)
	}
	if !bytes.Equal(got, plain[:p.Length()]) {
		t.Fatal("read after CloseWriters differs")
	}
	if err := ts.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
