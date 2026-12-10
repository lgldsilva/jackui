package local

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
)

// listCrypto serves a fixed namespace listing and records writes.
type listCrypto struct {
	fakeCrypto
	entries []CryptoEntry
	written map[string][]byte
}

func (l *listCrypto) List(string) ([]CryptoEntry, error) {
	if l.fail {
		return nil, errors.New("boom")
	}
	return l.entries, nil
}

func (l *listCrypto) WriteFile(abs string, data []byte) error {
	if l.fail {
		return errors.New("boom")
	}
	if l.written == nil {
		l.written = map[string][]byte{}
	}
	l.written[abs] = data
	return nil
}

func TestListEncryptedMapsNamespace(t *testing.T) {
	dir := t.TempDir()
	b := NewBrowser([]config.ExternalMount{{Name: "Crypt", Path: dir, Encrypt: true}})
	// No key store: fail closed, never list ciphertext names.
	if _, err := b.List("Crypt", ""); !errors.Is(err, ErrEncryptionUnavailable) {
		t.Fatalf("no store: %v", err)
	}
	b.SetCrypto(&listCrypto{entries: []CryptoEntry{
		{Name: "zeta.mkv", Size: 7},
		{Name: ".hidden", Size: 1},
		{Name: "notes.txt", Size: 3},
		{Name: "Shows", IsDir: true},
		{Name: "movie.mp4", Size: 100},
	}})
	got, err := b.List("Crypt", "sub")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	// Directories first, then files alphabetically; dotfiles dropped.
	want := []Entry{
		{Name: "Shows", Path: "sub/Shows", IsDir: true},
		{Name: "movie.mp4", Path: "sub/movie.mp4", Size: 100, IsPlayable: true},
		{Name: "notes.txt", Path: "sub/notes.txt", Size: 3},
		{Name: "zeta.mkv", Path: "sub/zeta.mkv", Size: 7, IsPlayable: true},
	}
	if len(got) != len(want) {
		t.Fatalf("entries = %+v", got)
	}
	for i := range want {
		g := got[i]
		if g.Name != want[i].Name || g.Path != want[i].Path || g.IsDir != want[i].IsDir ||
			g.Size != want[i].Size || g.IsPlayable != want[i].IsPlayable {
			t.Fatalf("entry %d = %+v, want %+v", i, g, want[i])
		}
	}
}

func TestListEncryptedPropagatesCryptoError(t *testing.T) {
	b := NewBrowser([]config.ExternalMount{{Name: "Crypt", Path: t.TempDir(), Encrypt: true}})
	b.SetCrypto(&listCrypto{fakeCrypto: fakeCrypto{fail: true}})
	if _, err := b.List("Crypt", ""); err == nil {
		t.Fatal("list swallowed crypto failure")
	}
	// An unknown mount and a traversal are refused before the crypto layer.
	if _, err := b.List("Nope", ""); err == nil {
		t.Fatal("unknown mount listed")
	}
	if _, err := b.List("Crypt", "../x"); err == nil {
		t.Fatal("traversal listed")
	}
}

func TestWriteFileForEncrypted(t *testing.T) {
	dir := t.TempDir()
	b := NewBrowser([]config.ExternalMount{{Name: "Crypt", Path: dir, Encrypt: true}})
	if b.CanWriteEncrypted() {
		t.Fatal("CanWriteEncrypted true without a store")
	}
	if err := b.WriteFileFor("Crypt", "a.txt", "", []byte("x")); !errors.Is(err, ErrEncryptionUnavailable) {
		t.Fatalf("no store: %v", err)
	}
	lc := &listCrypto{}
	b.SetCrypto(lc)
	if !b.CanWriteEncrypted() {
		t.Fatal("CanWriteEncrypted false with a store")
	}
	if err := b.WriteFileFor("Crypt", "d/a.txt", "", []byte("secret")); err != nil {
		t.Fatalf("WriteFileFor: %v", err)
	}
	if string(lc.written[filepath.Join(dir, "d", "a.txt")]) != "secret" {
		t.Fatalf("crypto got %v", lc.written)
	}
	// The plaintext must never reach the mount's disk directly.
	if _, err := os.Stat(filepath.Join(dir, "d")); err == nil {
		t.Fatal("encrypted write touched the disk outside the crypto layer")
	}
	lc.fail = true
	if err := b.WriteFileFor("Crypt", "a.txt", "", nil); err == nil {
		t.Fatal("crypto failure swallowed")
	}
	if err := b.WriteFileFor("Crypt", "../a.txt", "", nil); err == nil {
		t.Fatal("traversal write accepted")
	}
}

func TestWriteFileForPlainAtomic(t *testing.T) {
	dir := t.TempDir()
	b := NewBrowser([]config.ExternalMount{{Name: "Plain", Path: dir}})
	if err := b.WriteFileFor("Plain", "sub/a.txt", "", []byte("one")); err != nil {
		t.Fatalf("WriteFileFor: %v", err)
	}
	if err := b.WriteFileFor("Plain", "sub/a.txt", "", []byte("two")); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "sub", "a.txt"))
	if err != nil || string(got) != "two" {
		t.Fatalf("content = %q, %v", got, err)
	}
	left, _ := filepath.Glob(filepath.Join(dir, "sub", ".jackui-write-*"))
	if len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
	if err := b.WriteFileFor("Nope", "a.txt", "", nil); err == nil {
		t.Fatal("unknown mount written")
	}
	// A directory in the way makes the final rename fail and cleans the temp.
	if err := os.MkdirAll(filepath.Join(dir, "blocked"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := b.WriteFileFor("Plain", "blocked", "", []byte("x")); err == nil {
		t.Fatal("rename over a directory succeeded")
	}
	left, _ = filepath.Glob(filepath.Join(dir, ".jackui-write-*"))
	if len(left) != 0 {
		t.Fatalf("temp files left after failure: %v", left)
	}
}

func TestOpenFileForPlainDirectoryRefused(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	b := NewBrowser([]config.ExternalMount{{Name: "Plain", Path: dir}})
	if _, _, err := b.OpenFileFor("Plain", "d", ""); err == nil {
		t.Fatal("directory opened as a file")
	}
}

func TestDiskPathForWritePlainDirAndErrors(t *testing.T) {
	dir := t.TempDir()
	b := NewBrowser([]config.ExternalMount{{Name: "Plain", Path: dir}})
	got, err := b.DiskPathForWrite("Plain", "x/y", "", true)
	if err != nil || got != filepath.Join(dir, "x", "y") {
		t.Fatalf("got %q, %v", got, err)
	}
	if st, err := os.Stat(got); err != nil || !st.IsDir() {
		t.Fatalf("dir not created: %v", err)
	}
	if _, err := b.DiskPathForWrite("Plain", "../x", "", false); err == nil {
		t.Fatal("traversal accepted")
	}
	// A file where the parent should be makes MkdirAll fail.
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := b.DiskPathForWrite("Plain", "f/child", "", false); err == nil {
		t.Fatal("parent-is-file accepted")
	}
	if _, err := b.DiskPathForWrite("Plain", "f/child", "", true); err == nil {
		t.Fatal("dir under file accepted")
	}
}

// Regression (e2e encrypted matrix): a file created by WriteFileFor must show
// in the next listing of its folder, not wait for the list cache to expire.
func TestWriteFileForInvalidatesListing(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	b := NewBrowser([]config.ExternalMount{{Name: "Plain", Path: dir}})
	if got, err := b.List("Plain", "sub"); err != nil || len(got) != 0 {
		t.Fatalf("initial list = %v, %v", got, err)
	}
	if err := b.WriteFileFor("Plain", "sub/new.md", "", []byte("hi")); err != nil {
		t.Fatal(err)
	}
	got, err := b.List("Plain", "sub")
	if err != nil || len(got) != 1 || got[0].Name != "new.md" {
		t.Fatalf("list after write = %+v, %v", got, err)
	}
}
