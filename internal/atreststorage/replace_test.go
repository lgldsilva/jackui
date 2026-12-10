package atreststorage

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/atrest"
)

// replaceClient builds a client whose Replaceable answers allow and records
// every plaintext path it was asked about.
func replaceClient(t *testing.T, dir string, allow bool) (*Client, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var asked []string
	cl, err := NewClient(Spec{
		BaseDir:    dir,
		ScopeKey:   handleKey(9),
		Completion: storage.NewMapPieceCompletion(),
		Replaceable: func(infoHash, plainAbs string) bool {
			mu.Lock()
			defer mu.Unlock()
			asked = append(asked, infoHash+" "+plainAbs)
			return allow
		},
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return cl, &asked
}

// plantStale writes a container that this download cannot resume at
// Pack/a.bin: a foreign-size container under the same scope, or garbage.
func plantStale(t *testing.T, dir string, damaged bool) string {
	t.Helper()
	path := filepath.Join(dir, "Pack", "a.bin")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if damaged {
		if err := os.WriteFile(path, bytes.Repeat([]byte{0xA5}, atrest.HeaderSize+64), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := atrest.Create(f, 1234, handleKey(9), nil); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	return path
}

// Regression: a damaged container, or one of another size, at the protected
// name blocked an incomplete download forever. With the owner's consent it is
// replaced and the download completes into a fresh container.
func TestStaleContainerIsReplacedForAnIncompleteDownload(t *testing.T) {
	for _, damaged := range []bool{false, true} {
		dir := t.TempDir()
		info, plain := testInfo(t)
		path := plantStale(t, dir, damaged)
		cl, asked := replaceClient(t, dir, true)
		tw := openEngine(t, cl, info, metainfo.Hash{21})
		for i := 0; i < info.NumPieces(); i++ {
			writePiece(t, tw, info, plain, i)
		}
		_ = tw.Close()
		if want := (metainfo.Hash{21}).HexString() + " " + path; len(*asked) != 1 || (*asked)[0] != want {
			t.Fatalf("damaged=%v: Replaceable asked %v, want only %q", damaged, *asked, path)
		}
		got := make([]byte, 40<<10)
		tw2 := openEngine(t, newTestClient(t, dir), info, metainfo.Hash{21})
		if _, err := tw2.Piece(info.Piece(0)).ReadAt(got[:16<<10], 0); err != nil {
			t.Fatalf("damaged=%v: read back: %v", damaged, err)
		}
		_ = tw2.Close()
		if !bytes.Equal(got[:16<<10], plain[:16<<10]) {
			t.Fatalf("damaged=%v: replaced container holds the wrong bytes", damaged)
		}
	}
}

// A stale container the owner does not release (a completed download, or no
// policy at all) is never touched: the write fails closed and the bytes stay.
func TestStaleContainerIsKeptWithoutConsent(t *testing.T) {
	for _, damaged := range []bool{false, true} {
		dir := t.TempDir()
		info, plain := testInfo(t)
		path := plantStale(t, dir, damaged)
		before, _ := os.ReadFile(path)
		for _, cl := range []*Client{newTestClient(t, dir), first(replaceClient(t, dir, false))} {
			tw := openEngine(t, cl, info, metainfo.Hash{22})
			if _, err := tw.Piece(info.Piece(0)).WriteAt(plain[:16], 0); err == nil {
				t.Fatalf("damaged=%v: write over a kept stale container succeeded", damaged)
			}
			_ = tw.Close()
		}
		after, _ := os.ReadFile(path)
		if !bytes.Equal(before, after) {
			t.Fatalf("damaged=%v: a kept container was modified", damaged)
		}
	}
}

// Relocated seeding reads completed containers: they are never replaceable,
// even when the policy would say yes.
func TestSeedPathsNeverReplace(t *testing.T) {
	dir := t.TempDir()
	info, _ := testInfo(t)
	path := plantStale(t, dir, false)
	asked := 0
	cl, err := NewClient(Spec{
		BaseDir:     dir,
		ScopeKey:    handleKey(9),
		SeedPaths:   map[int]string{0: path, 1: filepath.Join(dir, "Pack", "b.bin")},
		Replaceable: func(string, string) bool { asked++; return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	tw := openEngine(t, cl, info, metainfo.Hash{23})
	defer tw.Close()
	if _, err := tw.Piece(info.Piece(0)).WriteAt(make([]byte, 16), 0); !errors.Is(err, ErrSizeMismatch) {
		t.Fatalf("seed-mode write = %v, want ErrSizeMismatch", err)
	}
	if asked != 0 {
		t.Fatalf("Replaceable consulted %d times in seed mode", asked)
	}
}

// An I/O failure is not staleness: only verdicts proving the header is not
// ours qualify (a size mismatch is decided separately, on sealed-ness).
func TestIsUnreadableHeaderClassification(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{atrest.ErrFormat, true},
		{atrest.ErrKey, false},
		{atrest.ErrVersion, false},
		{atrest.ErrNotEncrypted, true},
		{ErrSizeMismatch, false},
		{errors.New("input/output error"), false},
		{nil, false},
	} {
		if got := isUnreadableHeader(tc.err); got != tc.want {
			t.Errorf("isUnreadableHeader(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

// plantSealed writes a COMPLETE container of another size at Pack/a.bin: a
// library file (upload, migration, promote, a completed download whose row is
// gone), never an abandoned partial.
func plantSealed(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "Pack", "a.bin")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w, err := atrest.Create(f, 1234, handleKey(9), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteAt(bytes.Repeat([]byte{7}, 1234), 0); err != nil {
		t.Fatal(err)
	}
	if err := w.SealRange(0, 1234); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// Regression (review #4): a fully sealed container of another size may be
// someone's library file; it must fail closed even when the policy allows
// replacing, and its bytes must stay.
func TestFullySealedContainerOfAnotherSizeIsNeverReplaced(t *testing.T) {
	dir := t.TempDir()
	info, plain := testInfo(t)
	path := plantSealed(t, dir)
	before, _ := os.ReadFile(path)
	cl, asked := replaceClient(t, dir, true)
	tw := openEngine(t, cl, info, metainfo.Hash{24})
	if _, err := tw.Piece(info.Piece(0)).WriteAt(plain[:16], 0); !errors.Is(err, ErrSizeMismatch) {
		t.Fatalf("write over a sealed library file = %v, want ErrSizeMismatch", err)
	}
	_ = tw.Close()
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatal("a fully sealed container was modified")
	}
	if len(*asked) != 0 {
		t.Fatalf("the policy was consulted for a sealed container: %v", *asked)
	}
}

type errAfterHeader struct{ raw []byte }

func (e errAfterHeader) ReadAt(p []byte, off int64) (int, error) {
	if off == 0 {
		return copy(p, e.raw), nil
	}
	return 0, errors.New("input/output error")
}

// A sealed-ness probe that cannot read is not "partial": keep the container.
func TestContainerVerdictSizeMismatchIOErrorKeeps(t *testing.T) {
	path := plantStale(t, t.TempDir(), false)
	raw, _ := os.ReadFile(path)
	replaceable, err := containerVerdict(errAfterHeader{raw[:atrest.HeaderSize]}, path, 10, handleKey(9))
	if !errors.Is(err, ErrSizeMismatch) || replaceable {
		t.Fatalf("verdict = %v, replaceable=%v; want a kept size mismatch", err, replaceable)
	}
}

func first[A, B any](a A, _ B) A { return a }

type failingReaderAt struct{}

func (failingReaderAt) ReadAt([]byte, int64) (int, error) { return 0, errors.New("input/output error") }

// A header that cannot be read is an I/O failure, never a stale verdict: the
// container must not be replaced because the disk hiccupped.
func TestContainerVerdictKeepsIOErrorsApart(t *testing.T) {
	replaceable, err := containerVerdict(failingReaderAt{}, "x", 10, handleKey(9))
	if err == nil || replaceable {
		t.Fatalf("I/O failure verdict = %v (replaceable=%v), want a kept error", err, replaceable)
	}
	// A header cut short (crash inside Create) is a format verdict.
	short := bytes.NewReader([]byte(atrest.Magic))
	if replaceable, err := containerVerdict(short, "x", 10, handleKey(9)); err == nil || !replaceable {
		t.Fatalf("short header verdict = %v (replaceable=%v), want replaceable", err, replaceable)
	}
}

// Review 🟡: a well-formed container under another key (key mix-up, file
// copied from another mount) or a newer format (binary rollback) may be a
// finished file; it is never replaced, whatever the size.
func TestForeignKeyOrVersionContainerIsKept(t *testing.T) {
	var buf bytes.Buffer
	w := &memContainer{}
	if _, err := atrest.Create(w, 99, handleKey(3), nil); err != nil {
		t.Fatal(err)
	}
	buf.Write(w.data)
	if replaceable, err := containerVerdict(bytes.NewReader(buf.Bytes()), "x", 10, handleKey(9)); err == nil || replaceable {
		t.Fatalf("foreign key verdict = %v (replaceable=%v), want kept", err, replaceable)
	}
	newer := append([]byte(nil), buf.Bytes()...)
	newer[len(atrest.Magic)] = 0xEE // version byte after the magic
	if replaceable, err := containerVerdict(bytes.NewReader(newer), "x", 10, handleKey(3)); err == nil || replaceable {
		t.Fatalf("newer version verdict = %v (replaceable=%v), want kept", err, replaceable)
	}
}

type memContainer struct{ data []byte }

func (m *memContainer) WriteAt(p []byte, off int64) (int, error) {
	if end := int(off) + len(p); end > len(m.data) {
		m.data = append(m.data, make([]byte, end-len(m.data))...)
	}
	return copy(m.data[off:], p), nil
}

func (m *memContainer) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(m.data)) {
		return 0, io.EOF
	}
	n := copy(p, m.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (m *memContainer) Truncate(size int64) error {
	if int(size) <= len(m.data) {
		m.data = m.data[:size]
	}
	return nil
}

func (m *memContainer) Sync() error { return nil }
