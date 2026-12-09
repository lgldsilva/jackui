package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/vault"
)

func browserCryptoFixture(t *testing.T) (*browserCrypto, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "Media")
	key := make([]byte, vault.KeySize)
	for i := range key {
		key[i] = byte(i + 7)
	}
	mounts := func() []config.ExternalMount {
		return []config.ExternalMount{{Name: "Media", Path: root, Encrypt: true}}
	}
	resolver := newAtRestStorageResolver(&migrationLookup{key: key}, mounts)
	return newBrowserCrypto(resolver), root
}

func TestBrowserCryptoWriteAndRead(t *testing.T) {
	c, root := browserCryptoFixture(t)
	abs := filepath.Join(root, "Movies", "note.txt")
	if err := c.WriteFile(abs, []byte("encrypted note")); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	// On-disk name is a digest, not the plaintext name.
	dir, err := c.EnsurePath(filepath.Join(root, "Movies"), true)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() == "note.txt" {
			t.Fatal("plaintext name written to disk")
		}
	}
	rc, size, err := c.OpenRead(abs)
	if err != nil {
		t.Fatalf("OpenRead: %v", err)
	}
	defer rc.Close()
	if size != int64(len("encrypted note")) {
		t.Fatalf("size = %d", size)
	}
	got, _ := io.ReadAll(rc)
	if string(got) != "encrypted note" {
		t.Fatalf("content = %q", got)
	}
	// A rewritten file keeps working and never exposes plaintext.
	if err := c.WriteFile(abs, []byte("v2")); err != nil {
		t.Fatal(err)
	}
	rc2, _, err := c.OpenRead(abs)
	if err != nil {
		t.Fatal(err)
	}
	defer rc2.Close()
	got, _ = io.ReadAll(rc2)
	if string(got) != "v2" {
		t.Fatalf("rewritten content = %q", got)
	}
}

func TestBrowserCryptoRejectsPathsOutsideMount(t *testing.T) {
	c, _ := browserCryptoFixture(t)
	if _, _, err := c.OpenRead(filepath.Join(t.TempDir(), "other", "x")); err == nil {
		t.Fatal("OpenRead accepted a path outside the encrypted mount")
	}
	if err := c.WriteFile(filepath.Join(t.TempDir(), "x"), []byte("x")); err == nil {
		t.Fatal("WriteFile accepted a path outside the encrypted mount")
	}
}
