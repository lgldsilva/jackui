package local

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/atrestfs"
	"github.com/lgldsilva/jackui/internal/config"
	lb "github.com/lgldsilva/jackui/internal/local"
)

// Review 🟡: errors on encrypted paths reached the client raw (key-store
// detail, protected on-disk names). Plaintext paths keep the raw error.
func TestPublicFSError(t *testing.T) {
	vault, plain := t.TempDir(), t.TempDir()
	b := lb.NewBrowser([]config.ExternalMount{{Name: "Vault", Path: vault, Encrypt: true}, {Name: "Plain", Path: plain}})
	secret := fmt.Errorf("vault: unwrap key for scope 0xdeadbeef at %s/AbCdEf: %w", vault, errors.New("boom"))
	if got := PublicFSError(b, secret, filepath.Join(plain, "a")); got != secret {
		t.Fatalf("plaintext error rewritten: %v", got)
	}
	cases := map[error]string{
		secret: "operation failed",
		fmt.Errorf("x: %w", lb.ErrEncryptionUnavailable):   msgEncryptionUnavailable,
		fmt.Errorf("x %s: %w", vault, fs.ErrNotExist):      "not found",
		fmt.Errorf("x %s: %w", vault, fs.ErrExist):         "already exists",
		fmt.Errorf("x %s: %w", vault, errTransferMismatch): errTransferMismatch.Error(),
		fmt.Errorf("x %s: %w", vault, errSymlinkSource):    errSymlinkSource.Error(),
	}
	for in, want := range cases {
		got := PublicFSError(b, in, filepath.Join(plain, "a"), filepath.Join(vault, "b"))
		if !strings.Contains(got.Error(), want) || strings.Contains(got.Error(), vault) || strings.Contains(got.Error(), "deadbeef") {
			t.Fatalf("%v → %v, want %q", in, got, want)
		}
	}
	if PublicFSError(b, nil, vault) != nil || PublicFSError(nil, secret, vault) != secret {
		t.Fatal("nil handling")
	}
}

// Review ⚪: a plaintext symlink is never followed into an encrypted mount.
func TestTransferRefusesSymlinkIntoEncryptedMount(t *testing.T) {
	plain, vault, outside := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(plain, "link.mkv")
	if err := os.Symlink(filepath.Join(outside, "secret"), link); err != nil {
		t.Fatal(err)
	}
	b := lb.NewBrowser([]config.ExternalMount{{Name: "Plain", Path: plain}, {Name: "Vault", Path: vault, Encrypt: true}})
	b.SetCrypto(newEncFS(vault, map[string][]byte{}))
	err := TransferPathJob(t.Context(), b, link, filepath.Join(vault, "link.mkv"), nil)
	if !errors.Is(err, errSymlinkSource) {
		t.Fatalf("symlink transfer = %v", err)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatal("symlink source removed")
	}
}

func TestPublicFSErrorRekeying(t *testing.T) {
	b, _, root := newEncMount(t, nil)
	err := PublicFSError(b, fmt.Errorf("wrapped: %w", lb.ErrMountRekeying), filepath.Join(root, "x"))
	if err == nil || !strings.Contains(err.Error(), "re-keyed") {
		t.Fatalf("err = %v", err)
	}
}

func TestPublicFSErrorRetiredNamespace(t *testing.T) {
	b, _, root := newEncMount(t, nil)
	err := PublicFSError(b, fmt.Errorf("wrapped: %w", atrestfs.ErrRetired), filepath.Join(root, "x"))
	if err == nil || !strings.Contains(err.Error(), "re-keyed") {
		t.Fatalf("err = %v", err)
	}
}
