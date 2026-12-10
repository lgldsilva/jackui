package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
	lh "github.com/lgldsilva/jackui/internal/handlers/local"
	"github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/vault"
)

// T031 end to end over the REAL namespace and container format: plaintext
// mount ⇄ encrypted mount ⇄ second encrypted mount, then a volume inspection.

const opsCanary = "CANARY-PLAINTEXT-8c1f"

type opsFixture struct {
	b                  *local.Browser
	media, vault, flat string
}

func newOpsFixture(t *testing.T) opsFixture {
	t.Helper()
	base := t.TempDir()
	f := opsFixture{media: filepath.Join(base, "Media"), vault: filepath.Join(base, "Vault"), flat: filepath.Join(base, "Plain")}
	for _, d := range []string{f.media, f.vault, f.flat} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mounts := []config.ExternalMount{
		{Name: "Media", Path: f.media, Encrypt: true},
		{Name: "Vault", Path: f.vault, Encrypt: true},
		{Name: "Plain", Path: f.flat},
	}
	key := bytes.Repeat([]byte{9}, vault.KeySize)
	f.b = local.NewBrowser(mounts)
	f.b.SetCrypto(newBrowserCrypto(newAtRestStorageResolver(&migrationLookup{key: key}, func() []config.ExternalMount { return mounts })))
	return f
}

func (f opsFixture) read(t *testing.T, abs string) string {
	t.Helper()
	rc, _, err := f.b.OpenPath(abs)
	if err != nil {
		t.Fatalf("OpenPath(%s): %v", abs, err)
	}
	defer rc.Close()
	got, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return string(got)
}

// assertSealedVolume walks the raw volume: no plaintext name segment and no
// canary byte may appear anywhere under root.
func assertSealedVolume(t *testing.T, root string, names ...string) {
	t.Helper()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		for _, n := range names {
			if d.Name() == n {
				t.Errorf("plaintext name %q on the volume: %s", n, p)
			}
		}
		if d.IsDir() {
			return nil
		}
		raw, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		if bytes.Contains(raw, []byte(opsCanary)) {
			t.Errorf("plaintext bytes on the volume: %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestEncryptedTransfersEndToEnd(t *testing.T) {
	f := newOpsFixture(t)
	ctx := context.Background()
	src := filepath.Join(f.flat, "Show")
	if err := os.MkdirAll(filepath.Join(src, "S01"), 0o755); err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat(opsCanary, 5000) // several 16 KiB units
	for rel, body := range map[string]string{"S01/e1.mkv": big, "notes.txt": opsCanary, "empty.srt": ""} {
		if err := os.WriteFile(filepath.Join(src, rel), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// plaintext → encrypted: sealed, verified, source removed.
	inMedia := filepath.Join(f.media, "Library", "Show")
	if err := f.b.MkdirPath(filepath.Dir(inMedia)); err != nil {
		t.Fatal(err)
	}
	if err := lh.TransferPathJob(ctx, f.b, src, inMedia, nil); err != nil {
		t.Fatalf("plain → encrypted: %v", err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatal("plaintext source kept")
	}
	if got := f.read(t, filepath.Join(inMedia, "S01", "e1.mkv")); got != big {
		t.Fatal("sealed content differs")
	}
	assertSealedVolume(t, f.media, "Library", "Show", "S01", "e1.mkv", "notes.txt", "empty.srt")
	entries, err := f.b.Walk("Media", "", false)
	if err != nil || len(entries) != 3 {
		t.Fatalf("Walk = %+v, %v", entries, err)
	}

	// Same mount: namespace rename, no rewrite.
	renamed := filepath.Join(f.media, "Archive", "Show")
	if err := f.b.MkdirPath(filepath.Dir(renamed)); err != nil {
		t.Fatal(err)
	}
	before := diskFiles(t, f.media)
	if err := lh.TransferPathJob(ctx, f.b, inMedia, renamed, nil); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if after := diskFiles(t, f.media); after != before {
		t.Fatalf("a same-mount move rewrote containers (%d → %d files)", before, after)
	}
	if got := f.read(t, filepath.Join(renamed, "notes.txt")); got != opsCanary {
		t.Fatalf("after rename = %q", got)
	}

	// encrypted → other encrypted mount: re-sealed under that mount's names.
	inVault := filepath.Join(f.vault, "Show")
	if err := lh.TransferPathJob(ctx, f.b, renamed, inVault, nil); err != nil {
		t.Fatalf("encrypted → encrypted: %v", err)
	}
	if _, err := f.b.StatPath(renamed); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("source still resolvable: %v", err)
	}
	assertSealedVolume(t, f.vault, "Show", "S01", "e1.mkv", "notes.txt")

	// encrypted → plaintext: decrypted copy, encrypted source removed.
	out := filepath.Join(f.flat, "Show")
	if err := lh.TransferPathJob(ctx, f.b, inVault, out, nil); err != nil {
		t.Fatalf("encrypted → plain: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(out, "S01", "e1.mkv"))
	if err != nil || string(got) != big {
		t.Fatal("decrypted copy differs")
	}
	if info, err := os.Stat(filepath.Join(out, "empty.srt")); err != nil || info.Size() != 0 {
		t.Fatalf("empty file: %v", err)
	}
	if left, _ := f.b.Walk("Vault", "", false); len(left) != 0 {
		t.Fatalf("vault not emptied: %+v", left)
	}
}

func diskFiles(t *testing.T, root string) int {
	t.Helper()
	n := 0
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}

func TestBrowserCryptoOpsRefusals(t *testing.T) {
	f := newOpsFixture(t)
	ctx := context.Background()
	abs := filepath.Join(f.media, "a.bin")
	if err := f.b.CreateFromReader(ctx, abs, local.SealSource{R: strings.NewReader("abc"), Size: 3}); err != nil {
		t.Fatal(err)
	}
	// Existing target: refused before reading the source.
	r := strings.NewReader("zzz")
	if err := f.b.CreateFromReader(ctx, abs, local.SealSource{R: r, Size: 3}); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("overwrite = %v", err)
	}
	if r.Len() != 3 {
		t.Fatal("source consumed by a refused write")
	}
	// Short and long sources fail and publish nothing.
	for name, src := range map[string]local.SealSource{
		"short.bin": {R: strings.NewReader("ab"), Size: 3},
		"long.bin":  {R: strings.NewReader("abcd"), Size: 3},
	} {
		if err := f.b.CreateFromReader(ctx, filepath.Join(f.media, name), src); err == nil {
			t.Fatalf("%s accepted", name)
		}
		if _, err := f.b.StatPath(filepath.Join(f.media, name)); err == nil {
			t.Fatalf("%s published", name)
		}
	}
	if info, err := f.b.StatPath(abs); err != nil || info.Size != 3 || info.IsDir {
		t.Fatalf("Stat = %+v, %v", info, err)
	}
	// Rename across mounts is refused by the crypto layer itself.
	c := newBrowserCrypto(newAtRestStorageResolver(&migrationLookup{key: bytes.Repeat([]byte{9}, vault.KeySize)},
		func() []config.ExternalMount {
			return []config.ExternalMount{{Name: "Media", Path: f.media, Encrypt: true}, {Name: "Vault", Path: f.vault, Encrypt: true}}
		}))
	if err := c.Rename(abs, filepath.Join(f.vault, "a.bin")); !errors.Is(err, local.ErrCrossMountRename) {
		t.Fatalf("cross-mount rename = %v", err)
	}
	if err := c.Remove(filepath.Join(f.flat, "x")); err == nil {
		t.Fatal("Remove outside an encrypted mount accepted")
	}
	if _, err := c.Stat(filepath.Join(f.flat, "x")); err == nil {
		t.Fatal("Stat outside an encrypted mount accepted")
	}
	if err := c.SealFrom(ctx, filepath.Join(f.flat, "x"), local.SealSource{R: strings.NewReader(""), Size: 0}); err == nil {
		t.Fatal("SealFrom outside an encrypted mount accepted")
	}
	if err := c.Remove(abs); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Stat(abs); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Stat after Remove = %v", err)
	}
}

// Review 🔴: renaming a legacy (not yet migrated) plaintext file in place gave
// it a digest name that the migration later took for its plaintext name. It is
// now sealed into the new name, and its plaintext copy is gone.
func TestRenameLegacyEntrySealsInsteadOfRenaming(t *testing.T) {
	f := newOpsFixture(t)
	if err := os.WriteFile(filepath.Join(f.media, "old.mkv"), []byte(opsCanary), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(f.media, "OldDir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.media, "OldDir", "x.srt"), []byte(opsCanary), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := lh.TransferPathJob(ctx, f.b, filepath.Join(f.media, "old.mkv"), filepath.Join(f.media, "new.mkv"), nil); err != nil {
		t.Fatalf("legacy file rename: %v", err)
	}
	if err := lh.TransferPathJob(ctx, f.b, filepath.Join(f.media, "OldDir"), filepath.Join(f.media, "NewDir"), nil); err != nil {
		t.Fatalf("legacy dir rename: %v", err)
	}
	if got := f.read(t, filepath.Join(f.media, "new.mkv")); got != opsCanary {
		t.Fatalf("renamed content = %q", got)
	}
	if got := f.read(t, filepath.Join(f.media, "NewDir", "x.srt")); got != opsCanary {
		t.Fatalf("renamed dir content = %q", got)
	}
	for _, gone := range []string{"old.mkv", "OldDir"} {
		if _, err := f.b.StatPath(filepath.Join(f.media, gone)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s still resolves: %v", gone, err)
		}
	}
	assertSealedVolume(t, f.media, "old.mkv", "new.mkv", "OldDir", "NewDir", "x.srt")
	names, err := f.b.Walk("Media", "", false)
	if err != nil || len(names) != 2 {
		t.Fatalf("Walk = %+v, %v", names, err)
	}
}

// Review ⚪: a seal-copy that fails midway removed nothing it had written, so
// a retry was refused as a collision. The half-written destination goes; the
// source stays.
func TestFailedSealCopyRemovesPartialDestination(t *testing.T) {
	f := newOpsFixture(t)
	src := filepath.Join(f.flat, "Show")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a.mkv"), []byte(opsCanary), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hostname", filepath.Join(src, "z.lnk")); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(f.media, "Show")
	if err := lh.TransferPathJob(context.Background(), f.b, src, dst, nil); err == nil {
		t.Fatal("symlink inside the tree was sealed")
	}
	if _, err := f.b.StatPath(dst); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("partial destination kept: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(src, "a.mkv")); err != nil || string(b) != opsCanary {
		t.Fatal("source damaged")
	}
}

// Review 🟡: the failure cleanup removed the whole destination tree, taking
// along files other actors had put there. Only what the move wrote goes.
func TestFailedSealCopyKeepsForeignDestinationContent(t *testing.T) {
	f := newOpsFixture(t)
	src := filepath.Join(f.flat, "Show")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a.mkv"), []byte(opsCanary), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hostname", filepath.Join(src, "z.lnk")); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(f.media, "Show")
	if err := f.b.MkdirPath(dst); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dst, "other.mkv")
	if err := f.b.CreateFromReader(context.Background(), other, local.SealSource{R: strings.NewReader("keep"), Size: 4}); err != nil {
		t.Fatal(err)
	}
	if err := lh.TransferPathJob(context.Background(), f.b, src, dst, nil); err == nil {
		t.Fatal("symlink inside the tree was sealed")
	}
	if got := f.read(t, other); got != "keep" {
		t.Fatalf("foreign file = %q", got)
	}
	if _, err := f.b.StatPath(filepath.Join(dst, "a.mkv")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("this move's partial file kept: %v", err)
	}
}
