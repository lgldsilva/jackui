package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/vault"
)

type fakeScopeLookup struct {
	calls int
	key   []byte
	err   error
}

func (f *fakeScopeLookup) Scope(_ context.Context, name string) (vault.Scope, []byte, error) {
	f.calls++
	return vault.Scope{ID: "id-" + name, MountName: name}, f.key, f.err
}

func TestEncryptedMountFor(t *testing.T) {
	mounts := []config.ExternalMount{
		{Name: "Plain", Path: "/mnt/plain"},
		{Name: "Media", Path: "/mnt/media", Encrypt: true},
		{Name: "Nested", Path: "/mnt/media/picks", Encrypt: true},
	}
	cases := []struct {
		path string
		want string
		ok   bool
	}{
		{"/mnt/media", "Media", true},
		{"/mnt/media/Movies", "Media", true},
		{"/mnt/media/picks", "Nested", true},
		{"/mnt/media/picks/x", "Nested", true},
		{"/mnt/media2", "", false},
		{"/mnt/plain", "", false},
		{"/other", "", false},
	}
	for _, tc := range cases {
		got, ok := encryptedMountFor(mounts, tc.path)
		if ok != tc.ok || (ok && got.Name != tc.want) {
			t.Errorf("encryptedMountFor(%q) = %q,%v; want %q,%v", tc.path, got.Name, ok, tc.want, tc.ok)
		}
	}
}

func TestResolverLayoutMapsNames(t *testing.T) {
	root := filepath.Join(t.TempDir(), "media")
	if err := os.MkdirAll(filepath.Join(root, "Movies"), 0o755); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, vault.KeySize)
	for i := range key {
		key[i] = byte(i + 9)
	}
	lookup := &fakeScopeLookup{key: key}
	mounts := func() []config.ExternalMount {
		return []config.ExternalMount{{Name: "Media", Path: root, Encrypt: true}}
	}
	r := newAtRestStorageResolver(lookup, mounts)
	// Downloads into encrypted destinations are gated until T019 finalizes
	// through the namespace.
	if _, err := r.EncryptedStorage(filepath.Join(root, "Movies")); !errors.Is(err, ErrEncryptedDownloadsUnavailable) {
		t.Fatalf("downloads guard = %v, want ErrEncryptedDownloadsUnavailable", err)
	}
	enc, err := r.encryptedStorageLayout(filepath.Join(root, "Movies"))
	if err != nil {
		t.Fatalf("encryptedStorageLayout: %v", err)
	}
	if enc == nil || len(enc.ScopeKey) != vault.KeySize {
		t.Fatalf("override = %+v", enc)
	}
	// Directory mapping creates the protected directory and returns its digest.
	dir, err := enc.Layout(filepath.Join(root, "Shows"), true)
	if err != nil {
		t.Fatalf("layout dir: %v", err)
	}
	if filepath.Dir(dir) != root || len(filepath.Base(dir)) != 22 {
		t.Fatalf("mapped dir = %q", dir)
	}
	// File mapping keeps the protected parent and derives the file digest.
	file, err := enc.Layout(filepath.Join(root, "Movies", "Heat.mkv"), false)
	if err != nil {
		t.Fatalf("layout file: %v", err)
	}
	if filepath.Base(file) == "Heat.mkv" || len(filepath.Base(file)) != 22 {
		t.Fatalf("mapped file = %q", file)
	}
	if !strings.HasPrefix(file, filepath.Join(root, "Movies")) && !strings.HasPrefix(file, root+string(os.PathSeparator)) {
		t.Fatalf("mapped file escaped: %q", file)
	}
	// A plaintext destination has no override and no guard error.
	if enc, err := r.EncryptedStorage(filepath.Join(t.TempDir(), "plain")); err != nil || enc != nil {
		t.Fatalf("plaintext destination: %v, %v", enc, err)
	}
	// A path outside the mount is refused by Layout.
	if _, err := enc.Layout(filepath.Join(root, "..", "escape"), false); err == nil {
		t.Fatal("layout accepted a path leaving the mount")
	}
	// The scope lookup is cached per mount.
	before := lookup.calls
	_, _ = r.encryptedStorageLayout(filepath.Join(root, "Movies"))
	if lookup.calls != before {
		t.Fatal("scope lookup repeated for the same mount")
	}
}

func TestResolverFailsClosedOnLookupError(t *testing.T) {
	root := t.TempDir()
	lookup := &fakeScopeLookup{err: context.DeadlineExceeded}
	mounts := func() []config.ExternalMount {
		return []config.ExternalMount{{Name: "Media", Path: root, Encrypt: true}}
	}
	r := newAtRestStorageResolver(lookup, mounts)
	if _, err := r.EncryptedStorage(root); err == nil {
		t.Fatal("resolver ignored a scope lookup failure")
	}
}

func TestEncryptedSeedLayoutMapsContainers(t *testing.T) {
	root := filepath.Join(t.TempDir(), "media")
	key := make([]byte, vault.KeySize)
	for i := range key {
		key[i] = byte(i + 4)
	}
	lookup := &fakeScopeLookup{key: key}
	mounts := func() []config.ExternalMount {
		return []config.ExternalMount{{Name: "Media", Path: root, Encrypt: true}}
	}
	resolver := newAtRestStorageResolver(lookup, mounts)
	c := newBrowserCrypto(resolver)
	rel := filepath.Join("Movies", "a.mkv")
	if err := c.WriteFile(filepath.Join(root, rel), []byte("seeded")); err != nil {
		t.Fatal(err)
	}
	plain := map[int]string{0: filepath.Join(root, rel)}
	gotRoot, gotKey, containers, ok := resolver.EncryptedSeedLayout(plain)
	if !ok || gotRoot != root || len(gotKey) != vault.KeySize {
		t.Fatalf("layout = %q %d ok=%v", gotRoot, len(gotKey), ok)
	}
	disk, ok := containers[0]
	if !ok {
		t.Fatal("missing container")
	}
	if _, err := os.Stat(disk); err != nil {
		t.Fatalf("container: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, rel)); !os.IsNotExist(err) {
		t.Fatal("plaintext path should not exist for an encrypted mount")
	}
	// A path under the encrypted mount stays "encrypted" even when the file has
	// not been migrated yet: the adapter then refuses instead of falling back to
	// plaintext storage.
	_, _, emptyContainers, encrypted := resolver.EncryptedSeedLayout(map[int]string{0: filepath.Join(root, "not-there.mkv")})
	if !encrypted {
		t.Fatal("missing container must stay encrypted, not fall back")
	}
	if len(emptyContainers) != 0 {
		t.Fatalf("unexpected containers: %v", emptyContainers)
	}
}
