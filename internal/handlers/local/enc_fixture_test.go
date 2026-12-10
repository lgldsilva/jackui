package local

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/config"
	lb "github.com/lgldsilva/jackui/internal/local"
)

// encFS is a path-aware fake MountCrypto: the "plaintext" files live in memory
// keyed by their path relative to the mount root, and NOTHING is written to the
// mount's disk. Tests can therefore prove that a handler never touches the
// protected tree directly.
type encFS struct {
	root string

	mu      sync.Mutex
	files   map[string][]byte
	dirs    map[string]bool
	written map[string][]byte
	ensured map[string]bool // rel -> dir flag of the last EnsurePath
	opens   int

	failOpen   bool
	failList   bool
	failWrite  bool
	failEnsure bool
	failRemove bool
	tree       bool            // List returns the children of the requested directory
	renames    []string        // "from->to" for every Rename
	legacy     map[string]bool // rel paths with no sealed identity (Identity)
}

type encReader struct{ *bytes.Reader }

func (encReader) Close() error { return nil }

func newEncFS(root string, files map[string][]byte) *encFS {
	return &encFS{root: root, files: files, dirs: map[string]bool{}, written: map[string][]byte{}, ensured: map[string]bool{}}
}

func (e *encFS) rel(abs string) string {
	r, err := filepath.Rel(e.root, abs)
	if err != nil {
		return abs
	}
	return filepath.ToSlash(r)
}

func (e *encFS) OpenRead(abs string) (io.ReadSeekCloser, int64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.opens++
	if e.failOpen {
		return nil, 0, errors.New("crypto: open failed")
	}
	data, ok := e.files[e.rel(abs)]
	if !ok {
		return nil, 0, &fs.PathError{Op: "open", Path: abs, Err: fs.ErrNotExist}
	}
	return encReader{bytes.NewReader(data)}, int64(len(data)), nil
}

func (e *encFS) EnsurePath(abs string, dir bool) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.failEnsure {
		return "", errors.New("crypto: ensure failed")
	}
	e.ensured[e.rel(abs)] = dir
	return abs + ".enc", nil
}

func (e *encFS) WriteFile(abs string, data []byte) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.failWrite {
		return errors.New("crypto: write failed")
	}
	e.written[e.rel(abs)] = append([]byte(nil), data...)
	e.files[e.rel(abs)] = append([]byte(nil), data...)
	return nil
}

func (e *encFS) List(abs string) ([]lb.CryptoEntry, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.failList {
		return nil, errors.New("crypto: list failed")
	}
	if e.tree {
		return e.listTree(e.rel(abs)), nil
	}
	var out []lb.CryptoEntry
	for name, d := range e.files {
		if !strings.Contains(name, "/") {
			out = append(out, lb.CryptoEntry{Name: name, Size: int64(len(d))})
		}
	}
	return out, nil
}

func (e *encFS) openCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.opens
}

// newEncMount builds a Browser with one encrypted mount "Media" (plus the
// plaintext "Plain" mount) backed by an encFS holding files.
func newEncMount(t *testing.T, files map[string][]byte) (*lb.Browser, *encFS, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	root := t.TempDir()
	b := lb.NewBrowser([]config.ExternalMount{
		{Name: "Media", Path: root, Encrypt: true},
		{Name: "Plain", Path: t.TempDir()},
	})
	fsys := newEncFS(root, files)
	b.SetCrypto(fsys)
	return b, fsys, root
}

// assertNoDiskWrites fails when the encrypted mount's root received anything:
// plaintext (or any other raw) data must only travel through the crypto layer.
func assertNoDiskWrites(t *testing.T, root string) {
	t.Helper()
	ents, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 0 {
		t.Fatalf("encrypted mount root was touched directly: %v", ents)
	}
}

// wavBytes builds a tiny valid PCM WAV so ffprobe (when present) reports a real
// audio codec through the decrypted view.
func wavBytes() []byte {
	const rate, n = 8000, 800
	var buf bytes.Buffer
	w := func(v any) { _ = binary.Write(&buf, binary.LittleEndian, v) }
	buf.WriteString("RIFF")
	w(uint32(36 + n*2))
	buf.WriteString("WAVEfmt ")
	w(uint32(16))
	w(uint16(1))
	w(uint16(1))
	w(uint32(rate))
	w(uint32(rate * 2))
	w(uint16(2))
	w(uint16(16))
	buf.WriteString("data")
	w(uint32(n * 2))
	buf.Write(make([]byte, n*2))
	return buf.Bytes()
}

// mpeg4Video renders a 1s mpeg4-in-mp4 clip (not browser-direct-playable);
// skips when ffmpeg is absent.
func mpeg4Video(t *testing.T) []byte {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	out := filepath.Join(t.TempDir(), "v.mp4")
	cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=d=1:s=64x64:r=5",
		"-c:v", "mpeg4", "-y", out)
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot synthesize the clip: %v %s", err, msg)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func hasBinary(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}
