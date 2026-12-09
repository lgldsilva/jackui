package atreststorage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/atrest"
)

// Engine-shaped tests: they use storage.NewClient, which is what anacrolix's
// torrent engine itself uses. That wrapper checks piece-relative offsets and
// panics on overflow, so a storage that secretly expects absolute offsets fails
// here instead of in production.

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

// openEngine opens the client through the engine wrapper.
func openEngine(t *testing.T, cl *Client, info *metainfo.Info, hash metainfo.Hash) *storage.Torrent {
	t.Helper()
	tw, err := storage.NewClient(cl).OpenTorrent(context.Background(), info, hash)
	if err != nil {
		t.Fatalf("OpenTorrent: %v", err)
	}
	return tw
}

// writePiece writes one piece in 8 KiB chunks and reads every chunk back before
// completion, exactly the sequence the engine uses for hashing.
func writePiece(t *testing.T, tw *storage.Torrent, info *metainfo.Info, plain []byte, index int) {
	t.Helper()
	p := info.Piece(index)
	pi := tw.Piece(p)
	data := plain[p.Offset() : p.Offset()+p.Length()]
	const chunk = 8 << 10
	for off := int64(0); off < int64(len(data)); off += chunk {
		end := off + chunk
		if end > int64(len(data)) {
			end = int64(len(data))
		}
		n, err := pi.WriteAt(data[off:end], off)
		if err != nil || int64(n) != end-off {
			t.Fatalf("piece %d write at %d: n=%d err=%v", index, off, n, err)
		}
		got := make([]byte, end-off)
		if _, err := pi.ReadAt(got, off); err != nil && !errors.Is(err, io.EOF) {
			t.Fatalf("piece %d read your writes at %d: %v", index, off, err)
		}
		if !bytes.Equal(got, data[off:end]) {
			t.Fatalf("piece %d chunk %d not readable before completion", index, off)
		}
	}
	// WriteTo is the wrapper's hash path.
	var buf bytes.Buffer
	if _, err := pi.WriteTo(&buf); err != nil {
		t.Fatalf("piece %d WriteTo: %v", index, err)
	}
	if !bytes.Equal(buf.Bytes(), data) {
		t.Fatalf("piece %d hash readback differs", index)
	}
	if err := pi.MarkComplete(); err != nil {
		t.Fatalf("piece %d MarkComplete: %v", index, err)
	}
	if c := pi.Completion(); !c.Complete || c.Err != nil {
		t.Fatalf("piece %d completion = %+v", index, c)
	}
}

func TestEngineContractRoundTripAndResume(t *testing.T) {
	dir := t.TempDir()
	info, plain := testInfo(t)
	cl := newTestClient(t, dir)
	tw := openEngine(t, cl, info, metainfo.Hash{1})
	for i := 0; i < info.NumPieces(); i++ {
		writePiece(t, tw, info, plain, i)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// The volume holds ciphertext under the expected layout.
	for i, wantSize := range []int64{40 << 10, 20 << 10} {
		rel := []string{"a.bin", "b.bin"}[i]
		raw, err := os.ReadFile(filepath.Join(dir, "Pack", rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if !atrest.IsEncrypted(raw) {
			t.Fatalf("%s is not a container", rel)
		}
		if got := int64(len(raw)); got != atrest.CiphertextSize(wantSize, atrest.UnitSize) {
			t.Fatalf("%s size = %d, want %d", rel, got, atrest.CiphertextSize(wantSize, atrest.UnitSize))
		}
		if bytes.Contains(raw[:atrest.HeaderSize], plain[:256]) {
			t.Fatalf("%s leaked plaintext into its header", rel)
		}
	}

	// Resume with a fresh completion store: the containers are read back from
	// disk, not re-downloaded.
	cl2 := newTestClient(t, dir)
	tw2 := openEngine(t, cl2, info, metainfo.Hash{1})
	defer tw2.Close()
	for i := 0; i < info.NumPieces(); i++ {
		p := info.Piece(i)
		got := make([]byte, p.Length())
		if _, err := tw2.Piece(p).ReadAt(got, 0); err != nil && !errors.Is(err, io.EOF) {
			t.Fatalf("resume piece %d: %v", i, err)
		}
		if !bytes.Equal(got, plain[p.Offset():p.Offset()+p.Length()]) {
			t.Fatalf("resume piece %d differs", i)
		}
	}
}

func TestCompletionPersistsInSharedStore(t *testing.T) {
	dir := t.TempDir()
	info, plain := testInfo(t)
	completion := storage.NewMapPieceCompletion()
	key := bytes.Repeat([]byte{4}, atrest.KeySize)
	cl, err := NewClient(Spec{BaseDir: dir, ScopeKey: key, Completion: completion})
	if err != nil {
		t.Fatal(err)
	}
	tw := openEngine(t, cl, info, metainfo.Hash{9})
	writePiece(t, tw, info, plain, 0)
	_ = tw.Close()
	cl2, err := NewClient(Spec{BaseDir: dir, ScopeKey: key, Completion: completion})
	if err != nil {
		t.Fatal(err)
	}
	tw2 := openEngine(t, cl2, info, metainfo.Hash{9})
	defer tw2.Close()
	if c := tw2.Piece(info.Piece(0)).Completion(); !c.Complete {
		t.Fatal("completion did not persist")
	}
}

func TestReadBeforeAnyWriteIsEOF(t *testing.T) {
	dir := t.TempDir()
	info, _ := testInfo(t)
	tw := openEngine(t, newTestClient(t, dir), info, metainfo.Hash{6})
	defer tw.Close()
	if _, err := tw.Piece(info.Piece(3)).ReadAt(make([]byte, 8), 0); !errors.Is(err, io.EOF) {
		t.Fatalf("read before write: %v", err)
	}
}

func TestCloseWritersKeepsReads(t *testing.T) {
	dir := t.TempDir()
	info, plain := testInfo(t)
	tw := openEngine(t, newTestClient(t, dir), info, metainfo.Hash{7})
	p := info.Piece(0)
	writePiece(t, tw, info, plain, 0)
	if err := tw.CloseWriters(); err != nil {
		t.Fatalf("CloseWriters: %v", err)
	}
	got := make([]byte, p.Length())
	if _, err := tw.Piece(p).ReadAt(got, 0); err != nil {
		t.Fatalf("read after CloseWriters: %v", err)
	}
	if !bytes.Equal(got, plain[:p.Length()]) {
		t.Fatal("read after CloseWriters differs")
	}
	_ = tw.Close()
}

func TestNewClientValidation(t *testing.T) {
	if _, err := NewClient(Spec{BaseDir: t.TempDir(), ScopeKey: []byte{1}}); !errors.Is(err, ErrScopeKey) {
		t.Fatalf("short scope key: %v", err)
	}
	info, _ := testInfo(t)
	cl, err := NewClient(Spec{BaseDir: t.TempDir(), ScopeKey: bytes.Repeat([]byte{1}, atrest.KeySize)})
	if err != nil {
		t.Fatal(err)
	}
	tw, err := openEngineErr(cl, info)
	if err != nil {
		t.Fatalf("defaults: %v", err)
	}
	_ = tw.Close()
}

func openEngineErr(cl *Client, info *metainfo.Info) (*storage.Torrent, error) {
	return storage.NewClient(cl).OpenTorrent(context.Background(), info, metainfo.Hash{3})
}

func TestOpenTorrentRejectsEscapingPaths(t *testing.T) {
	info, _ := testInfo(t)
	cl, err := NewClient(Spec{
		BaseDir:  t.TempDir(),
		ScopeKey: bytes.Repeat([]byte{1}, atrest.KeySize),
		TorrentDir: func(base string, _ *metainfo.Info, _ metainfo.Hash) string {
			return filepath.Join(base, "..", "escape")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openEngineErr(cl, info); !errors.Is(err, ErrLayout) {
		t.Fatalf("escaping torrent dir: %v", err)
	}
	// Default maker sanitizes a hostile torrent name.
	hostile := *info
	hostile.Name = ".."
	cl2, err := NewClient(Spec{BaseDir: t.TempDir(), ScopeKey: bytes.Repeat([]byte{1}, atrest.KeySize)})
	if err != nil {
		t.Fatal(err)
	}
	tw, err := openEngineErr(cl2, &hostile)
	if err != nil {
		t.Fatalf("hostile name: %v", err)
	}
	_ = tw.Close()
}

func TestSymlinkedDirectoryIsRejected(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(base, "Pack")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	info, _ := testInfo(t)
	cl, err := NewClient(Spec{BaseDir: base, ScopeKey: bytes.Repeat([]byte{1}, atrest.KeySize)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openEngineErr(cl, info); !errors.Is(err, ErrLayout) {
		t.Fatalf("symlinked torrent dir: %v", err)
	}
}

func TestSizeMismatchFailsClosed(t *testing.T) {
	dir := t.TempDir()
	info, plain := testInfo(t)
	tw := openEngine(t, newTestClient(t, dir), info, metainfo.Hash{5})
	writePiece(t, tw, info, plain, 0)
	_ = tw.Close()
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
	tw2 := openEngine(t, newTestClient(t, dir), info, metainfo.Hash{5})
	defer tw2.Close()
	if _, err := tw2.Piece(info.Piece(0)).ReadAt(make([]byte, 16), 0); !errors.Is(err, ErrSizeMismatch) {
		t.Fatalf("size mismatch: %v", err)
	}
}

func TestReaderRejectsDamagedContainer(t *testing.T) {
	dir := t.TempDir()
	info, plain := testInfo(t)
	tw := openEngine(t, newTestClient(t, dir), info, metainfo.Hash{10})
	writePiece(t, tw, info, plain, 0)
	_ = tw.Close()
	f, err := os.OpenFile(filepath.Join(dir, "Pack", "a.bin"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte{0xFF}, atrest.HeaderSize+atrest.NonceSize+3); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	tw2 := openEngine(t, newTestClient(t, dir), info, metainfo.Hash{10})
	defer tw2.Close()
	if _, err := tw2.Piece(info.Piece(0)).ReadAt(make([]byte, 16), 0); !errors.Is(err, atrest.ErrDamage) {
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
	tw := openEngine(t, newTestClient(t, dir), info, metainfo.Hash{11})
	defer tw.Close()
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
	// The layout validation refuses before any byte is written: a path whose
	// parent is a regular file cannot become a container directory.
	if _, err := openEngineErr(cl, info); err == nil {
		t.Fatal("layout under a file path was accepted")
	}
	_ = plain
}

func TestOutOfOrderPiecesCatchOffsetBugs(t *testing.T) {
	dir := t.TempDir()
	info, plain := testInfo(t)
	tw := openEngine(t, newTestClient(t, dir), info, metainfo.Hash{20})
	defer tw.Close()
	// Write only piece 2 (it straddles both files); pieces 0 and 1 are untouched.
	writePiece(t, tw, info, plain, 2)
	// A read of an untouched piece must be zeros, never bytes that belong to
	// another piece. A storage that treats piece-relative offsets as absolute
	// would serve piece 2's data here.
	got := make([]byte, info.Piece(0).Length())
	n, err := tw.Piece(info.Piece(0)).ReadAt(got, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("untouched piece 0: %v", err)
	}
	if n > 0 && !bytes.Equal(got[:n], make([]byte, n)) {
		t.Fatal("untouched piece served another piece's bytes")
	}
	// Complete the rest out of order, cross-reading every completed piece.
	done := map[int]bool{2: true}
	for _, i := range []int{0, 3, 1} {
		writePiece(t, tw, info, plain, i)
		done[i] = true
		for j := range done {
			p := info.Piece(j)
			buf := make([]byte, p.Length())
			if _, err := tw.Piece(p).ReadAt(buf, 0); err != nil && !errors.Is(err, io.EOF) {
				t.Fatalf("piece %d after %d: %v", j, i, err)
			}
			if !bytes.Equal(buf, plain[p.Offset():p.Offset()+p.Length()]) {
				t.Fatalf("piece %d differs after writing %d", j, i)
			}
		}
	}
}

func TestSymlinkPlantedAfterOpenIsRejected(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	info := &metainfo.Info{
		Name:        "Solo",
		PieceLength: atrest.UnitSize,
		Length:      atrest.UnitSize,
		Pieces:      make([]byte, 20),
	}
	cl, err := NewClient(Spec{
		BaseDir:  base,
		ScopeKey: bytes.Repeat([]byte{6}, atrest.KeySize),
		FilePath: func(storage.FilePathMakerOpts) string { return filepath.Join("sub", "x.bin") },
	})
	if err != nil {
		t.Fatal(err)
	}
	tw := openEngine(t, cl, info, metainfo.Hash{21})
	defer tw.Close()
	// Layout validated at open; now plant a link between open and first write.
	if err := os.MkdirAll(filepath.Join(base, "Solo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(base, "Solo", "sub")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := tw.Piece(info.Piece(0)).WriteAt(make([]byte, atrest.UnitSize), 0); !errors.Is(err, ErrLayout) {
		t.Fatalf("write through a planted symlink: %v, want ErrLayout", err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("container written outside the mount: %v", entries[0].Name())
	}
}

func TestSymlinkPlantedBetweenReopensIsRejected(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	info := &metainfo.Info{
		Name:        "Solo",
		PieceLength: atrest.UnitSize,
		Length:      atrest.UnitSize,
		Pieces:      make([]byte, 20),
	}
	plain := bytes.Repeat([]byte{7}, atrest.UnitSize)
	tw := openEngine(t, newTestClient(t, base), info, metainfo.Hash{22})
	p := info.Piece(0)
	if _, err := tw.Piece(p).WriteAt(plain, 0); err != nil {
		t.Fatal(err)
	}
	if err := tw.Piece(p).MarkComplete(); err != nil {
		t.Fatal(err)
	}
	if err := tw.CloseWriters(); err != nil {
		t.Fatal(err)
	}
	// Replace the whole torrent directory with a link outside the mount.
	if err := os.RemoveAll(filepath.Join(base, "Solo")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(base, "Solo")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := tw.Piece(p).ReadAt(make([]byte, 16), 0); !errors.Is(err, ErrLayout) {
		t.Fatalf("read through a planted parent symlink: %v, want ErrLayout", err)
	}
	if _, err := tw.Piece(p).WriteAt(plain, 0); !errors.Is(err, ErrLayout) {
		t.Fatalf("re-opened write through a planted symlink: %v, want ErrLayout", err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("something landed outside the mount: %v", entries[0].Name())
	}
}

func TestLayoutMapsPlaintextNames(t *testing.T) {
	dir := t.TempDir()
	info := &metainfo.Info{
		Name:        "Solo",
		PieceLength: atrest.UnitSize,
		Length:      atrest.UnitSize,
		Pieces:      make([]byte, 20),
	}
	plain := bytes.Repeat([]byte{3}, atrest.UnitSize)
	// Map every path to a ".enc" sibling, creating parents like the real
	// namespace does.
	layout := func(abs string, dirTarget bool) (string, error) {
		if dirTarget {
			if err := os.MkdirAll(abs+".enc", 0o755); err != nil {
				return "", err
			}
			return abs + ".enc", nil
		}
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return "", err
		}
		return abs + ".enc", nil
	}
	cl, err := NewClient(Spec{
		BaseDir:  dir,
		ScopeKey: bytes.Repeat([]byte{8}, atrest.KeySize),
		Layout:   layout,
	})
	if err != nil {
		t.Fatal(err)
	}
	tw := openEngine(t, cl, info, metainfo.Hash{30})
	defer tw.Close()
	p := info.Piece(0)
	if _, err := tw.Piece(p).WriteAt(plain, 0); err != nil {
		t.Fatal(err)
	}
	if err := tw.Piece(p).MarkComplete(); err != nil {
		t.Fatal(err)
	}
	mapped := filepath.Join(dir, "Solo.enc", "x.bin.enc")
	if _, err := os.Stat(mapped); err != nil {
		// Single-file torrents land under Solo.enc/<name>.enc; the exact file
		// name is the default maker's, so look for any container in the dir.
		entries, derr := os.ReadDir(filepath.Join(dir, "Solo.enc"))
		if derr != nil {
			t.Fatalf("mapped dir: %v", derr)
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".enc") {
				mapped = filepath.Join(dir, "Solo.enc", e.Name())
				break
			}
		}
	}
	raw, err := os.ReadFile(mapped)
	if err != nil {
		t.Fatalf("mapped container: %v", err)
	}
	if !atrest.IsEncrypted(raw) {
		t.Fatal("mapped file is not a container")
	}
	if _, err := os.Stat(filepath.Join(dir, "Solo")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("plaintext directory was created")
	}
	got := make([]byte, len(plain))
	if _, err := tw.Piece(p).ReadAt(got, 0); err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatal("read through layout differs")
	}
}
