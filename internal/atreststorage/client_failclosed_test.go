package atreststorage

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/atrest"
)

func spec(base string) Spec {
	return Spec{BaseDir: base, ScopeKey: bytes.Repeat([]byte{2}, atrest.KeySize)}
}

func mustClient(t *testing.T, s Spec) *Client {
	t.Helper()
	cl, err := NewClient(s)
	if err != nil {
		t.Fatal(err)
	}
	return cl
}

func soloInfo() *metainfo.Info {
	return &metainfo.Info{Name: "Solo", PieceLength: atrest.UnitSize, Length: atrest.UnitSize, Pieces: make([]byte, 20)}
}

func TestOpenTorrentRejectsEscapingLayouts(t *testing.T) {
	info, _ := testInfo(t)
	base := t.TempDir()
	outside := t.TempDir()
	cases := map[string]Spec{
		"file maker escapes the torrent dir": func() Spec {
			s := spec(base)
			s.FilePath = func(storage.FilePathMakerOpts) string { return filepath.Join("..", "..", "x") }
			return s
		}(),
		"file maker returns the torrent dir itself": func() Spec {
			s := spec(base)
			s.FilePath = func(storage.FilePathMakerOpts) string { return "." }
			return s
		}(),
		"layout maps the directory outside the base": func() Spec {
			s := spec(base)
			s.Layout = func(abs string, dir bool) (string, error) {
				if dir {
					return outside, nil
				}
				return abs, nil
			}
			return s
		}(),
		"layout maps a file outside the base": func() Spec {
			s := spec(base)
			s.Layout = func(abs string, dir bool) (string, error) {
				if dir {
					return abs, nil
				}
				return filepath.Join(outside, "f"), nil
			}
			return s
		}(),
	}
	for name, s := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := openEngineErr(mustClient(t, s), info); !errors.Is(err, ErrLayout) {
				t.Fatalf("OpenTorrent = %v, want ErrLayout", err)
			}
		})
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("something landed outside the base: %v", entries[0].Name())
	}
}

func TestOpenTorrentPropagatesLayoutErrors(t *testing.T) {
	info, _ := testInfo(t)
	boom := errors.New("layout exploded")
	for _, failDir := range []bool{true, false} {
		s := spec(t.TempDir())
		s.Layout = func(abs string, dir bool) (string, error) {
			if dir == failDir {
				return "", boom
			}
			return abs, nil
		}
		if _, err := openEngineErr(mustClient(t, s), info); !errors.Is(err, boom) {
			t.Fatalf("failDir=%v: OpenTorrent = %v, want the layout error", failDir, err)
		}
	}
}

func TestOpenTorrentRejectsSymlinkedMappedFile(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "Solo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(base, "Solo", "Solo")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := openEngineErr(mustClient(t, spec(base)), soloInfo()); !errors.Is(err, ErrLayout) {
		t.Fatalf("OpenTorrent over a symlinked file = %v, want ErrLayout", err)
	}
}

func TestSeedPathsRelocatedMode(t *testing.T) {
	base := t.TempDir()
	info := soloInfo()
	key := bytes.Repeat([]byte{2}, atrest.KeySize)

	existing := filepath.Join(base, "already.bin")
	h := &fileHandle{path: existing, size: info.Length, key: key}
	if _, err := h.writeAt(bytes.Repeat([]byte{5}, atrest.UnitSize), 0); err != nil {
		t.Fatal(err)
	}
	if err := h.sealRange(0, info.Length); err != nil {
		t.Fatal(err)
	}
	if err := h.close(); err != nil {
		t.Fatal(err)
	}

	s := spec(base)
	s.SeedPaths = map[int]string{0: existing}
	tw, err := openEngineErr(mustClient(t, s), info)
	if err != nil {
		t.Fatalf("relocated open: %v", err)
	}
	defer tw.Close()
	got := make([]byte, 32)
	if _, err := tw.Piece(info.Piece(0)).ReadAt(got, 0); err != nil || !bytes.Equal(got, bytes.Repeat([]byte{5}, 32)) {
		t.Fatalf("seed read = %v, %v", got, err)
	}
	// Relocated mode never creates directories under the mount.
	if entries, _ := os.ReadDir(base); len(entries) != 1 {
		t.Fatalf("relocated open created entries: %d", len(entries))
	}

	for name, paths := range map[string]map[int]string{
		"no entry for the file":  {7: existing},
		"empty path":             {0: ""},
		"path outside the base":  {0: filepath.Join(t.TempDir(), "x.bin")},
		"path is the base":       {0: base},
		"path above the base":    {0: filepath.Dir(base)},
		"traversal inside paths": {0: filepath.Join(base, "..", "x")},
	} {
		t.Run(name, func(t *testing.T) {
			s := spec(base)
			s.SeedPaths = paths
			if _, err := openEngineErr(mustClient(t, s), info); !errors.Is(err, ErrLayout) {
				t.Fatalf("OpenTorrent = %v, want ErrLayout", err)
			}
		})
	}
}

func TestSafeTorrentName(t *testing.T) {
	for in, want := range map[string]string{
		"":          "torrent",
		"  ":        "torrent",
		".":         "torrent",
		"..":        "torrent",
		"a/b":       "torrent",
		`a\b`:       "torrent",
		" Movie  ":  "Movie",
		"Movie.mkv": "Movie.mkv",
	} {
		if got := safeTorrentName(in); got != want {
			t.Errorf("safeTorrentName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRejectSymlinkedComponentsStatFailure(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "f")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// A component beneath a regular file cannot be stat'ed (ENOTDIR): refuse
	// rather than assume it is harmless.
	if err := rejectSymlinkedComponents(base, filepath.Join(file, "child")); !errors.Is(err, ErrLayout) {
		t.Fatalf("ENOTDIR component = %v, want ErrLayout", err)
	}
	if err := rejectSymlinkedComponents(base, base); err != nil {
		t.Fatalf("base itself = %v", err)
	}
}

func TestMarkCompleteRefusesIncompletePiece(t *testing.T) {
	info, plain := testInfo(t)
	dir := t.TempDir()
	cl := mustClient(t, Spec{BaseDir: dir, ScopeKey: bytes.Repeat([]byte{2}, atrest.KeySize), Completion: storage.NewMapPieceCompletion()})
	tw := openEngine(t, cl, info, metainfo.Hash{40})
	defer tw.Close()
	pi := tw.Piece(info.Piece(0))
	// Only the first half of piece 0 arrives.
	if _, err := pi.WriteAt(plain[:8<<10], 0); err != nil {
		t.Fatal(err)
	}
	if err := pi.MarkComplete(); err == nil {
		t.Fatal("MarkComplete succeeded for a half-written piece")
	}
	if c := pi.Completion(); c.Complete {
		t.Fatal("an incomplete piece was recorded as complete")
	}
	// A piece whose file was never touched is refused the same way.
	if err := tw.Piece(info.Piece(3)).MarkComplete(); !errors.Is(err, atrest.ErrIncomplete) {
		t.Fatalf("MarkComplete on a never-written file = %v, want ErrIncomplete", err)
	}
	if err := pi.MarkNotComplete(); err != nil {
		t.Fatal(err)
	}
}

func TestReadSpanningFilesReportsShortRead(t *testing.T) {
	info, plain := testInfo(t)
	tw := openEngine(t, newTestClient(t, t.TempDir()), info, metainfo.Hash{41})
	defer tw.Close()
	writePiece(t, tw, info, plain, 0)
	// Piece 2 straddles a.bin's tail and b.bin, which nothing wrote yet.
	pc := tw.Piece(info.Piece(2))
	n, err := pc.ReadAt(make([]byte, 16<<10), 0)
	if err == nil || n >= 16<<10 {
		t.Fatalf("read into a file nothing created returned %d bytes, %v", n, err)
	}
}

func TestOpenTorrentEmptyFileFailureClosesHandles(t *testing.T) {
	base := t.TempDir()
	info := &metainfo.Info{
		Name:        "Pack",
		PieceLength: 16 << 10,
		Pieces:      make([]byte, 20),
		Files:       []metainfo.FileInfo{{Path: []string{"blocked", "e.nfo"}, Length: 0}, {Path: []string{"r.bin"}, Length: 16 << 10}},
	}
	// "blocked" is a regular file, so the empty file's directory cannot exist.
	if err := os.MkdirAll(filepath.Join(base, "Pack"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "Pack", "blocked"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := openEngineErr(mustClient(t, spec(base)), info); err == nil {
		t.Fatal("OpenTorrent created an empty file under a regular file")
	}
}
