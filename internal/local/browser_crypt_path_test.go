package local

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
)

func pathTestBrowser(t *testing.T) (*Browser, string, string) {
	t.Helper()
	plain, enc := t.TempDir(), t.TempDir()
	b := NewBrowser([]config.ExternalMount{{Name: "Plain", Path: plain}, {Name: "Enc", Path: enc, Encrypt: true}})
	return b, plain, enc
}

func TestPathHelpersPlaintext(t *testing.T) {
	b, plain, _ := pathTestBrowser(t)
	ctx := context.Background()
	abs := filepath.Join(plain, "d", "a.txt")
	var seen int64
	if err := b.CreateFromReader(ctx, abs, SealSource{R: strings.NewReader("hello"), Size: 5, OnBytes: func(n int64) { seen += n }}); err != nil {
		t.Fatal(err)
	}
	if seen != 5 {
		t.Fatalf("progress = %d", seen)
	}
	if err := b.CreateFromReader(ctx, abs, SealSource{R: strings.NewReader("x"), Size: 1}); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("clobber = %v", err)
	}
	if err := b.CreateFromReader(ctx, filepath.Join(plain, "short"), SealSource{R: strings.NewReader("ab"), Size: 3}); err == nil {
		t.Fatal("short source accepted")
	}
	if _, err := os.Stat(filepath.Join(plain, "short")); !os.IsNotExist(err) {
		t.Fatal("short write published")
	}
	info, err := b.StatPath(abs)
	if err != nil || info.IsDir || info.Size != 5 {
		t.Fatalf("StatPath = %+v, %v", info, err)
	}
	if _, err := b.StatPath(filepath.Join(plain, "nope")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing = %v", err)
	}
	rc, n, err := b.OpenPath(abs)
	if err != nil || n != 5 {
		t.Fatalf("OpenPath = %d, %v", n, err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(got) != "hello" {
		t.Fatalf("content = %q", got)
	}
	if _, _, err := b.OpenPath(filepath.Join(plain, "d")); err == nil {
		t.Fatal("OpenPath on a directory accepted")
	}
	if _, _, err := b.OpenPath(filepath.Join(plain, "nope")); err == nil {
		t.Fatal("OpenPath on a missing file accepted")
	}
	if err := b.MkdirPath(filepath.Join(plain, "x", "y")); err != nil {
		t.Fatal(err)
	}
	ents, err := b.ListPath(plain)
	if err != nil || len(ents) != 2 {
		t.Fatalf("ListPath = %+v, %v", ents, err)
	}
	if _, err := b.ListPath(filepath.Join(plain, "nope")); err == nil {
		t.Fatal("ListPath on a missing dir accepted")
	}
	if err := b.RemovePath(filepath.Join(plain, "d")); err != nil {
		t.Fatal(err)
	}
	if _, enc := b.EncryptedMountOf(abs); enc {
		t.Fatal("plaintext path reported encrypted")
	}
}

func TestPathHelpersFailClosedWithoutKeyStore(t *testing.T) {
	b, _, enc := pathTestBrowser(t)
	abs := filepath.Join(enc, "a.mkv")
	if name, ok := b.EncryptedMountOf(abs); !ok || name != "Enc" {
		t.Fatalf("EncryptedMountOf = %q, %v", name, ok)
	}
	checks := map[string]error{
		"stat":   func() error { _, err := b.StatPath(abs); return err }(),
		"open":   func() error { _, _, err := b.OpenPath(abs); return err }(),
		"list":   func() error { _, err := b.ListPath(enc); return err }(),
		"mkdir":  b.MkdirPath(abs),
		"remove": b.RemovePath(abs),
		"rename": b.RenameEncrypted(abs, abs+"2"),
		"create": b.CreateFromReader(context.Background(), abs, SealSource{R: strings.NewReader(""), Size: 0}),
		"walk":   func() error { _, err := b.Walk("Enc", "", false); return err }(),
	}
	for name, err := range checks {
		if !errors.Is(err, ErrEncryptionUnavailable) {
			t.Errorf("%s = %v, want ErrEncryptionUnavailable", name, err)
		}
	}
	if entries, _ := os.ReadDir(enc); len(entries) != 0 {
		t.Fatalf("fail-closed helpers touched the encrypted mount: %v", entries)
	}
}

func TestRenameEncryptedRefusesCrossing(t *testing.T) {
	b, plain, enc := pathTestBrowser(t)
	b.SetCrypto(&fakeCrypto{})
	if err := b.RenameEncrypted(filepath.Join(plain, "a"), filepath.Join(enc, "a")); !errors.Is(err, ErrCrossMountRename) {
		t.Fatalf("plain → enc rename = %v", err)
	}
}

// treeCrypto is a minimal directory-aware MountCrypto for the walk tests.
type treeCrypto struct {
	fakeCrypto
	dirs map[string][]CryptoEntry
}

func (c *treeCrypto) List(abs string) ([]CryptoEntry, error) {
	e, ok := c.dirs[abs]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return e, nil
}

func (c *treeCrypto) Stat(abs string) (CryptoEntry, error) {
	if _, ok := c.dirs[abs]; ok {
		return CryptoEntry{Name: filepath.Base(abs), IsDir: true}, nil
	}
	return CryptoEntry{Name: filepath.Base(abs), Size: 1}, nil
}

func TestWalkEncryptedUsesPlaintextNames(t *testing.T) {
	root := t.TempDir()
	b := NewBrowser([]config.ExternalMount{{Name: "Enc", Path: root, Encrypt: true}})
	b.SetCrypto(&treeCrypto{dirs: map[string][]CryptoEntry{
		root:                           {{Name: "Show", IsDir: true}, {Name: "a.mkv", Size: 10}, {Name: ".hidden.mkv", Size: 1}, {Name: ".thumbs", IsDir: true}},
		filepath.Join(root, "Show"):    {{Name: "e1.mkv", Size: 20}, {Name: "e1.nfo", Size: 2}},
		filepath.Join(root, ".thumbs"): {{Name: "x.jpg", Size: 3}},
	}})
	all, err := b.Walk("Enc", "", false)
	if err != nil || len(all) != 3 {
		t.Fatalf("Walk = %+v, %v", all, err)
	}
	media, err := b.Walk("Enc", "Show", true)
	if err != nil || len(media) != 1 || media[0].Path != "Show/e1.mkv" || media[0].Size != 20 {
		t.Fatalf("media walk = %+v, %v", media, err)
	}
	if _, err := b.Walk("Enc", "a.mkv", false); err == nil {
		t.Fatal("walk of a file accepted")
	}
	if _, err := b.Walk("Enc", "Missing/x", false); err == nil {
		t.Fatal("walk of a missing dir accepted")
	}
}

// Review ⚪: one damaged subdirectory used to fail the whole encrypted walk
// (and the dedup scan with it); like the plaintext walk it is now skipped.
func TestWalkEncryptedSkipsUnreadableSubdir(t *testing.T) {
	root := t.TempDir()
	b := NewBrowser([]config.ExternalMount{{Name: "Enc", Path: root, Encrypt: true}})
	b.SetCrypto(&treeCrypto{dirs: map[string][]CryptoEntry{
		root: {{Name: "Broken", IsDir: true}, {Name: "a.mkv", Size: 10}},
	}})
	all, err := b.Walk("Enc", "", false)
	if err != nil || len(all) != 1 || all[0].Path != "a.mkv" {
		t.Fatalf("Walk = %+v, %v", all, err)
	}
}

// Review ⚪: a relative mount path must still mark its files as encrypted.
func TestEncryptedMountOfRelativeMountPath(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("vault", 0o755); err != nil {
		t.Fatal(err)
	}
	b := NewBrowser([]config.ExternalMount{{Name: "Vault", Path: "vault", Encrypt: true}})
	abs, err := filepath.Abs(filepath.Join("vault", "a.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	if name, ok := b.EncryptedMountOf(abs); !ok || name != "Vault" {
		t.Fatalf("EncryptedMountOf(%s) = %q, %v", abs, name, ok)
	}
}
