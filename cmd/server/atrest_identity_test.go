package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/local"
)

func TestBrowserCryptoIdentity(t *testing.T) {
	c, root := browserCryptoFixture(t)
	file := filepath.Join(root, "alice", "Movies", "note.txt")
	if err := c.WriteFile(file, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	dir, err := c.Identity(filepath.Join(root, "alice", "Movies"))
	if err != nil || !dir.IsDir {
		t.Fatalf("dir identity = %+v, %v", dir, err)
	}
	f, err := c.Identity(file)
	if err != nil || f.IsDir || f.Ancestors[0] != dir.ID {
		t.Fatalf("file identity = %+v, %v", f, err)
	}
	// A legacy plaintext file maps to local.ErrNoIdentity.
	if err := os.WriteFile(filepath.Join(root, "legacy.txt"), []byte("plain"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Identity(filepath.Join(root, "legacy.txt")); !errors.Is(err, local.ErrNoIdentity) {
		t.Fatalf("legacy: err = %v", err)
	}
	if _, err := c.Identity(filepath.Join(root, "missing")); err == nil {
		t.Fatal("missing item resolved")
	}
	if _, err := c.Identity(filepath.Join(t.TempDir(), "x")); err == nil {
		t.Fatal("path outside every mount resolved")
	}
}

func TestBrowserIdentityForThroughTheBrowser(t *testing.T) {
	c, root := browserCryptoFixture(t)
	b := local.NewBrowser([]config.ExternalMount{
		{Name: "Media", Path: root, Encrypt: true},
		{Name: "Plain", Path: t.TempDir()},
	})
	if _, err := b.IdentityFor("Media", "x"); !errors.Is(err, local.ErrEncryptionUnavailable) {
		t.Fatalf("no crypto: err = %v", err)
	}
	b.SetCrypto(c)
	if err := c.WriteFile(filepath.Join(root, "a", "b.txt"), []byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.IdentityFor("Media", "a/b.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.IdentityFor("Plain", "a"); !errors.Is(err, local.ErrNotEncryptedMount) {
		t.Fatalf("plain mount: err = %v", err)
	}
	if _, err := b.IdentityFor("Media", "../escape"); err == nil {
		t.Fatal("traversal accepted")
	}
}
