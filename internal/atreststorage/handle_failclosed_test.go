package atreststorage

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/atrest"
)

const handleUnit = atrest.UnitSize

func handleKey(b byte) []byte { return bytes.Repeat([]byte{b}, atrest.KeySize) }

// newHandle builds a fileHandle for a container of `units` units under a fresh
// base directory.
func newHandle(t *testing.T, units int) *fileHandle {
	t.Helper()
	base := t.TempDir()
	return &fileHandle{
		base: base,
		path: filepath.Join(base, "sub", "f.bin"),
		size: int64(units) * handleUnit,
		key:  handleKey(4),
	}
}

func unitData(b byte) []byte { return bytes.Repeat([]byte{b}, handleUnit) }

func TestSealRangeRefusesNeverWrittenContainer(t *testing.T) {
	h := newHandle(t, 2)
	if err := h.sealRange(0, handleUnit); !errors.Is(err, atrest.ErrIncomplete) {
		t.Fatalf("sealRange on a never-written file = %v, want ErrIncomplete", err)
	}
	// No directories or header may be left behind by the refusal.
	if _, err := os.Stat(filepath.Dir(h.path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refusal created %s", filepath.Dir(h.path))
	}
}

func TestSealRangeRefusesAMissingUnitOnResume(t *testing.T) {
	h := newHandle(t, 3)
	if _, err := h.writeAt(unitData(1), 0); err != nil {
		t.Fatal(err)
	}
	if err := h.closeWriter(); err != nil {
		t.Fatal(err)
	}
	// A restarted process: no writer yet, container on disk with 1 of 3 units.
	again := &fileHandle{base: h.base, path: h.path, size: h.size, key: h.key}
	defer again.close()
	if err := again.sealRange(0, 2*handleUnit); err == nil {
		t.Fatal("sealRange succeeded over a unit that was never written")
	}
	if err := again.sealRange(0, handleUnit); err != nil {
		t.Fatalf("sealRange over the written unit: %v", err)
	}
}

func TestSealRangeOpenWriterFailureOnResume(t *testing.T) {
	h := newHandle(t, 1)
	if err := os.MkdirAll(filepath.Dir(h.path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.path, bytes.Repeat([]byte{0xAA}, 64), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := h.sealRange(0, handleUnit); err == nil {
		t.Fatal("sealRange resumed a damaged container")
	}
}

func TestWriterResumeRefusesWrongSizeAndWrongKey(t *testing.T) {
	h := newHandle(t, 2)
	if _, err := h.writeAt(unitData(2), 0); err != nil {
		t.Fatal(err)
	}
	if err := h.close(); err != nil {
		t.Fatal(err)
	}
	wrongSize := &fileHandle{base: h.base, path: h.path, size: 5 * handleUnit, key: h.key}
	if _, err := wrongSize.writeAt(unitData(3), 0); !errors.Is(err, ErrSizeMismatch) {
		t.Fatalf("resume with another size = %v, want ErrSizeMismatch", err)
	}
	if wrongSize.wf != nil || wrongSize.w != nil {
		t.Fatal("a refused resume left handles open")
	}
	wrongKey := &fileHandle{base: h.base, path: h.path, size: h.size, key: handleKey(77)}
	if _, err := wrongKey.writeAt(unitData(3), 0); !errors.Is(err, atrest.ErrKey) {
		t.Fatalf("resume with the wrong key = %v, want ErrKey", err)
	}
	// Neither refusal touched the original bytes.
	reader := &fileHandle{base: h.base, path: h.path, size: h.size, key: h.key}
	defer reader.close()
	got := make([]byte, 16)
	if _, err := reader.readAt(got, 0); err != nil || !bytes.Equal(got, bytes.Repeat([]byte{2}, 16)) {
		t.Fatalf("original content = %v, %v", got, err)
	}
}

func TestOpenWriterFailures(t *testing.T) {
	h := newHandle(t, 1)
	// A regular file where the directory should be.
	if err := os.WriteFile(filepath.Join(h.base, "sub"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := h.writeAt(unitData(1), 0); err == nil {
		t.Fatal("writeAt succeeded with a file in the directory's place")
	}
	if err := h.ensureContainer(); err == nil {
		t.Fatal("ensureContainer succeeded with a file in the directory's place")
	}
	// Out-of-range writes are refused by the container, never extended.
	ok := newHandle(t, 1)
	defer ok.close()
	if _, err := ok.writeAt(unitData(1), handleUnit); err == nil {
		t.Fatal("write past the declared size accepted")
	}
}

func TestKernelRefusesSymlinkedFinalComponent(t *testing.T) {
	// base == "" skips the layout walk, so only the O_NOFOLLOW open stands
	// between a planted link and the outside file.
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(outside, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "f.bin")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	h := &fileHandle{path: link, size: handleUnit, key: handleKey(4)}
	if _, err := h.writeAt(unitData(1), 0); !errors.Is(err, ErrLayout) {
		t.Fatalf("writeAt through a link = %v, want ErrLayout", err)
	}
	if _, err := h.readAt(make([]byte, 4), 0); !errors.Is(err, ErrLayout) {
		t.Fatalf("readAt through a link = %v, want ErrLayout", err)
	}
	if st, _ := os.Stat(outside); st.Size() != 0 {
		t.Fatal("bytes were written through the symlink")
	}
}

func TestOpenReaderFailClosed(t *testing.T) {
	cases := map[string]struct{ content []byte }{
		"truncated header": {content: []byte("tiny")},
		"zeroed header":    {content: make([]byte, atrest.HeaderSize)},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHandle(t, 1)
			if err := os.MkdirAll(filepath.Dir(h.path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(h.path, c.content, 0o644); err != nil {
				t.Fatal(err)
			}
			if n, err := h.readAt(make([]byte, 8), 0); err == nil || n != 0 {
				t.Fatalf("readAt = %d, %v, want a failure and no data", n, err)
			}
			if h.rf != nil || h.r != nil {
				t.Fatal("a refused container stayed open")
			}
		})
	}
	// A valid container read with the wrong scope key.
	h := newHandle(t, 1)
	if _, err := h.writeAt(unitData(1), 0); err != nil {
		t.Fatal(err)
	}
	if err := h.sealRange(0, handleUnit); err != nil {
		t.Fatal(err)
	}
	if err := h.close(); err != nil {
		t.Fatal(err)
	}
	wrong := &fileHandle{base: h.base, path: h.path, size: h.size, key: handleKey(88)}
	if _, err := wrong.readAt(make([]byte, 8), 0); !errors.Is(err, atrest.ErrKey) {
		t.Fatalf("readAt with the wrong key = %v, want ErrKey", err)
	}
}

func TestReaderIsInvalidatedByLaterWrites(t *testing.T) {
	h := newHandle(t, 1)
	defer h.close()
	if _, err := h.writeAt(unitData(1), 0); err != nil {
		t.Fatal(err)
	}
	if err := h.sealRange(0, handleUnit); err != nil {
		t.Fatal(err)
	}
	if err := h.closeWriter(); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 8)
	if _, err := h.readAt(got, 0); err != nil || got[0] != 1 {
		t.Fatalf("first read = %v, %v", got, err)
	}
	if h.r == nil {
		t.Fatal("reader was not opened")
	}
	// Re-write the unit (a piece failed its hash and was re-downloaded).
	if _, err := h.writeAt(unitData(9), 0); err != nil {
		t.Fatal(err)
	}
	if err := h.sealRange(0, handleUnit); err != nil {
		t.Fatal(err)
	}
	if err := h.closeWriter(); err != nil {
		t.Fatal(err)
	}
	if _, err := h.readAt(got, 0); err != nil || got[0] != 9 {
		t.Fatalf("read after rewrite = %v, %v; stale cache served", got, err)
	}
}

func TestSameFileCheck(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f")
	if err := os.WriteFile(path, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := sameFileCheck(f, path); err != nil || got != f {
		t.Fatalf("same file refused: %v", err)
	}
	// The inode behind path changed after the open: refuse and close.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := sameFileCheck(f, path); !errors.Is(err, ErrLayout) {
		t.Fatalf("swapped inode = %v, want ErrLayout", err)
	}
	if _, err := f.Stat(); err == nil {
		t.Fatal("refused handle was left open")
	}
	g, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sameFileCheck(g, filepath.Join(dir, "absent")); !errors.Is(err, ErrLayout) {
		t.Fatalf("missing path = %v, want ErrLayout", err)
	}
}

func TestEnsureContainerAndCloseLifecycle(t *testing.T) {
	h := newHandle(t, 2)
	if err := h.ensureContainer(); err != nil {
		t.Fatal(err)
	}
	if h.w != nil || h.wf != nil {
		t.Fatal("ensureContainer kept the writer open")
	}
	raw, err := os.ReadFile(h.path)
	if err != nil || len(raw) < atrest.HeaderSize || !atrest.IsEncrypted(raw) {
		t.Fatalf("container = %d bytes, %v", len(raw), err)
	}
	if _, err := h.writeAt(unitData(1), 0); err != nil {
		t.Fatal(err)
	}
	// With a live writer, ensureContainer is a no-op.
	if err := h.ensureContainer(); err != nil {
		t.Fatal(err)
	}
	if h.w == nil {
		t.Fatal("ensureContainer closed a live writer")
	}
	if err := h.closeWriter(); err != nil {
		t.Fatal(err)
	}
	if err := h.closeWriter(); err != nil {
		t.Fatalf("second closeWriter = %v", err)
	}
	if err := h.close(); err != nil {
		t.Fatal(err)
	}
	if err := h.close(); err != nil {
		t.Fatalf("second close = %v", err)
	}
}
