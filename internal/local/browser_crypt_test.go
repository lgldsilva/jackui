package local

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
)

// fakeCrypto records calls and serves fixed plaintext.
type fakeCrypto struct {
	openAbs  string
	openSize int64
	ensure   string
	ensureOK bool
	fail     bool
}

func (f *fakeCrypto) OpenRead(abs string) (io.ReadSeekCloser, int64, error) {
	f.openAbs = abs
	if f.fail {
		return nil, 0, errors.New("boom")
	}
	data := []byte("plaintext")
	return closerReader{bytes.NewReader(data)}, int64(len(data)), nil
}

func (f *fakeCrypto) EnsurePath(abs string, dir bool) (string, error) {
	f.ensure, f.ensureOK = abs, dir
	if f.fail {
		return "", errors.New("boom")
	}
	return abs + ".protected", nil
}

func (f *fakeCrypto) WriteFile(abs string, data []byte) error {
	f.ensure = abs
	if f.fail {
		return errors.New("boom")
	}
	return nil
}

func (f *fakeCrypto) List(string) ([]CryptoEntry, error) {
	if f.fail {
		return nil, errors.New("boom")
	}
	return []CryptoEntry{{Name: "a.mkv", Size: 10}, {Name: "Shows", IsDir: true}}, nil
}

// closerReader adapts bytes.Reader to io.ReadSeekCloser.
type closerReader struct{ *bytes.Reader }

func (closerReader) Close() error { return nil }

func testBrowser(t *testing.T, mounts []config.ExternalMount) *Browser {
	t.Helper()
	return NewBrowser(mounts)
}

func TestOpenFileForPlainMount(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.mkv"), []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := testBrowser(t, []config.ExternalMount{{Name: "Media", Path: dir}})
	rc, size, err := b.OpenFileFor("Media", "a.mkv", "")
	if err != nil {
		t.Fatalf("OpenFileFor: %v", err)
	}
	defer rc.Close()
	if size != 3 {
		t.Fatalf("size = %d", size)
	}
	got, _ := io.ReadAll(rc)
	if string(got) != "abc" {
		t.Fatalf("content = %q", got)
	}
	if _, _, err := b.OpenFileFor("Media", "missing.mkv", ""); err == nil {
		t.Fatal("missing file opened")
	}
	if _, _, err := b.OpenFileFor("Media", "../escape.mkv", ""); err == nil {
		t.Fatal("traversal opened")
	}
}

func TestOpenFileForEncryptedMount(t *testing.T) {
	dir := t.TempDir()
	b := testBrowser(t, []config.ExternalMount{{Name: "Media", Path: dir, Encrypt: true}})
	if !b.MountEncrypted("Media") {
		t.Fatal("MountEncrypted false")
	}
	// Fail closed without a key store: never fall back to ciphertext.
	if _, _, err := b.OpenFileFor("Media", "a.mkv", ""); !errors.Is(err, ErrEncryptionUnavailable) {
		t.Fatalf("no store: %v, want ErrEncryptionUnavailable", err)
	}
	crypt := &fakeCrypto{}
	b.SetCrypto(crypt)
	rc, size, err := b.OpenFileFor("Media", "a.mkv", "")
	if err != nil {
		t.Fatalf("encrypted open: %v", err)
	}
	_ = rc.Close()
	if size != int64(len("plaintext")) {
		t.Fatalf("size = %d", size)
	}
	if crypt.openAbs != filepath.Join(dir, "a.mkv") {
		t.Fatalf("OpenRead got %q", crypt.openAbs)
	}
	// A failing key store is an error, not a plaintext fallback.
	crypt.fail = true
	if _, _, err := b.OpenFileFor("Media", "a.mkv", ""); err == nil {
		t.Fatal("failing crypto fell back")
	}
}

func TestDiskPathForWrite(t *testing.T) {
	dir := t.TempDir()
	b := testBrowser(t, []config.ExternalMount{
		{Name: "Plain", Path: filepath.Join(dir, "plain")},
		{Name: "Crypt", Path: filepath.Join(dir, "crypt"), Encrypt: true},
	})
	// Plaintext: parents are created, the file itself is not.
	got, err := b.DiskPathForWrite("Plain", "sub/a.mkv", "", false)
	if err != nil {
		t.Fatalf("plain write path: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(got)); err != nil {
		t.Fatalf("plain parent missing: %v", err)
	}
	if _, err := os.Stat(got); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("plain write path created the file")
	}
	// Encrypted without a store fails closed.
	if _, err := b.DiskPathForWrite("Crypt", "a.mkv", "", false); !errors.Is(err, ErrEncryptionUnavailable) {
		t.Fatalf("no store: %v", err)
	}
	crypt := &fakeCrypto{}
	b.SetCrypto(crypt)
	got, err = b.DiskPathForWrite("Crypt", "sub/a.mkv", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(dir, "crypt", "sub", "a.mkv")+".protected" || crypt.ensureOK {
		t.Fatalf("encrypted write path = %q, dir=%v", got, crypt.ensureOK)
	}
	if _, err := b.DiskPathForWrite("Crypt", "sub", "", true); err != nil || !crypt.ensureOK {
		t.Fatalf("encrypted dir path: %v dir=%v", err, crypt.ensureOK)
	}
}

func TestMountEncryptedUnknown(t *testing.T) {
	b := testBrowser(t, nil)
	if b.MountEncrypted("nope") {
		t.Fatal("unknown mount reported encrypted")
	}
}
