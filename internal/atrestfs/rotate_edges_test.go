package atrestfs

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/atrest"
)

func TestReadHeaderEdges(t *testing.T) {
	dir := t.TempDir()
	short := filepath.Join(dir, "short")
	if err := os.WriteFile(short, []byte("tiny"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readHeader(short); !errors.Is(err, atrest.ErrNotEncrypted) {
		t.Fatalf("short file: %v", err)
	}
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, bytes.Repeat([]byte{'x'}, atrest.HeaderSize+10), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readHeader(plain); !errors.Is(err, atrest.ErrNotEncrypted) {
		t.Fatalf("plaintext file: %v", err)
	}
	if _, err := readHeader(filepath.Join(dir, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing file: %v", err)
	}
	if _, err := readHeader(dir); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("directory: %v", err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(plain, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readHeader(link); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("symlink followed: %v", err)
	}
	if err := writeHeader(link, []byte("x")); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("write through a symlink: %v", err)
	}
	if err := writeHeader(filepath.Join(dir, "missing"), []byte("x")); err == nil {
		t.Fatal("write to a missing file succeeded")
	}
}

func TestRewrapHeaderLeavesNonContainersAlone(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "legacy.txt")
	if err := os.WriteFile(plain, []byte("legacy plaintext"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rewrapHeader(plain, newKeyByte(1), newKeyByte(2)); err != nil {
		t.Fatalf("plaintext file: %v", err)
	}
	if got, _ := os.ReadFile(plain); string(got) != "legacy plaintext" {
		t.Fatalf("plaintext rewritten: %q", got)
	}
	if err := rewrapHeader(filepath.Join(dir, "missing"), newKeyByte(1), newKeyByte(2)); err == nil {
		t.Fatal("missing container rewrapped")
	}
}

func TestRewrapHeaderRefusesAForeignContainer(t *testing.T) {
	ns, _, _ := rotationTree(t)
	disk, err := ns.Resolve("a.bin")
	if err != nil {
		t.Fatal(err)
	}
	if err := rewrapHeader(disk, newKeyByte(9), newKeyByte(8)); err == nil {
		t.Fatal("a header sealed under another key was rewrapped")
	}
}

func TestRotationSetupErrors(t *testing.T) {
	if _, err := NewRotation(t.TempDir(), newKeyByte(1), []byte("short")); !errors.Is(err, atrest.ErrKey) {
		t.Fatalf("short new key: %v", err)
	}
	rot, err := NewRotation(t.TempDir(), newKeyByte(1), newKeyByte(2))
	if err != nil {
		t.Fatal(err)
	}
	if err := rot.Run(context.Background()); err == nil {
		t.Fatal("rotation of an unmarked root")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, root, _ := rotationTree(t)
	rot, err = NewRotation(root, newKeyByte(1), newKeyByte(2))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rot.CountFiles(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled count: %v", err)
	}
	if _, err := (&Rotation{root: filepath.Join(root, "nope")}).CountFiles(context.Background()); err == nil {
		t.Fatal("count of a missing root succeeded")
	}
}

// Plain (never adopted) directories hold nothing protected; a vanished
// container leaves only its index entry; an empty protected directory may
// have no index at all. None of them stops the rotation.
func TestRotationToleratesLegacyAndVanishedEntries(t *testing.T) {
	ns, root, want := rotationTree(t)
	if err := os.MkdirAll(filepath.Join(root, "plain-dir", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	gone, err := ns.Resolve("bob/b.bin")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	delete(want, "bob/b.bin")
	empty, err := ns.EnsureDir("empty")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(empty, atrest.IndexName))
	rot, err := NewRotation(root, ns.scopeKey, newKeyByte(77))
	if err != nil {
		t.Fatal(err)
	}
	if err := rot.Run(context.Background()); err != nil {
		t.Fatalf("rotation: %v", err)
	}
	for rel, data := range want {
		if got := readThrough(t, root, newKeyByte(77), rel); !bytes.Equal(got, data) {
			t.Fatalf("%s: content changed", rel)
		}
	}
	rotated, err := OpenExisting(root, newKeyByte(77))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rotated.List("empty"); err != nil {
		t.Fatalf("empty protected dir after rotation: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "plain-dir", "sub")); err != nil {
		t.Fatalf("plain directory touched: %v", err)
	}
	assertNoJournals(t, root)
}

func TestRotationRefusesADamagedIndex(t *testing.T) {
	ns, root, _ := rotationTree(t)
	dir, err := ns.Resolve("bob")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, atrest.IndexName), []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	rot, err := NewRotation(root, ns.scopeKey, newKeyByte(78))
	if err != nil {
		t.Fatal(err)
	}
	if err := rot.Run(context.Background()); err == nil {
		t.Fatal("a damaged index was rotated")
	}
}

// A journal left beside a header that still opens with the OLD key (crash
// after the journal write, before the header write) is stale: dropped, and
// the rewrap proceeds.
func TestStaleJournalBeforeTheHeaderWrite(t *testing.T) {
	ns, _, _ := rotationTree(t)
	disk, err := ns.Resolve("a.bin")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := readHeader(disk)
	if err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(filepath.Dir(disk), journalPrefix+filepath.Base(disk))
	if err := os.WriteFile(journal, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rewrapHeader(disk, ns.scopeKey, newKeyByte(79)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(journal); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("journal left behind: %v", err)
	}
	after, _ := readHeader(disk)
	if _, err := atrest.UnwrapFileKey(after, newKeyByte(79)); err != nil {
		t.Fatalf("header not rewrapped: %v", err)
	}
}

// A container in a directory the rotation cannot write fails closed (journal
// first, nothing changed) and resumes once the directory is writable.
func TestRewrapFailsClosedOnAReadOnlyDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	ns, _, _ := rotationTree(t)
	disk, err := ns.Resolve("a.bin")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(disk)
	d, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.Chmod(0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Chmod(0o755) })
	before, _ := readHeader(disk)
	if err := rewrapHeader(disk, ns.scopeKey, newKeyByte(80)); err == nil {
		t.Fatal("rewrap without a journal succeeded")
	}
	if after, _ := readHeader(disk); !bytes.Equal(before, after) {
		t.Fatal("header changed without its journal")
	}
	if err := d.Chmod(0o755); err != nil {
		t.Fatal(err)
	}
	if err := rewrapHeader(disk, ns.scopeKey, newKeyByte(80)); err != nil {
		t.Fatalf("resume: %v", err)
	}
}

func TestRewrappedHeaderRejectsACorruptHeader(t *testing.T) {
	ns, _, _ := rotationTree(t)
	disk, err := ns.Resolve("a.bin")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := readHeader(disk)
	if err != nil {
		t.Fatal(err)
	}
	bad := append([]byte(nil), raw...)
	for i := 40; i < 200; i++ {
		bad[i] ^= 0xff
	}
	if _, err := rewrappedHeader(bad, ns.scopeKey, newKeyByte(81)); err == nil {
		t.Fatal("a corrupt header was rewrapped")
	}
}
