package handlers

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// T031: a completed download promoted INTO an encrypted mount is sealed through
// the name layer, never os.Rename'd (which would drop plaintext names and bytes
// into the protected tree) and never preceded by a plaintext os.MkdirAll.
func TestPromoteIntoEncryptedDestinationSeals(t *testing.T) {
	store := hgAStore(t)
	srcDir := t.TempDir()
	vault := t.TempDir()
	d := hgACompletedDownload(t, store, srcDir, "movie.mkv")
	mc := &memCrypto{root: vault, files: map[string][]byte{}}
	b := local.NewBrowser([]config.ExternalMount{{Name: "Vault", Path: vault, Encrypt: true}})
	b.SetCrypto(mc)

	o := &promoteOpts{store: store, s: streamer.NewForTesting(), sharedDir: vault, userID: 0, id: d.ID, b: b}
	plan, err := promotePreparePlan(o)
	if err != nil || plan == nil {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	if plan.srcInfo != nil || plan.files != 1 || plan.bytes != 7 {
		t.Fatalf("plan not routed to the crypto transfer: %+v", plan)
	}
	if err := runPromotePlan(o, plan, nil); err != nil {
		t.Fatalf("run: %v", err)
	}
	if string(mc.files["movie.mkv"]) != "payload" {
		t.Fatalf("sealed = %v", mc.files)
	}
	if _, err := os.Stat(d.FilePath); !os.IsNotExist(err) {
		t.Fatal("plaintext source kept")
	}
	if entries, _ := os.ReadDir(vault); len(entries) != 0 {
		t.Fatalf("raw writes in the encrypted mount: %v", entries)
	}
	got, _ := store.Get(context.Background(), 0, d.ID)
	if got == nil || got.FilePath != filepath.Join(vault, "movie.mkv") {
		t.Fatalf("row not re-pointed: %+v", got)
	}

	// A second promote onto the now-existing sealed name is a collision.
	d2 := hgACompletedDownload(t, store, t.TempDir(), "movie.mkv")
	o.id = d2.ID
	if _, err := promotePreparePlan(o); err == nil || !strings.Contains(err.Error(), "destination already exists") {
		t.Fatalf("collision = %v", err)
	}
}

func TestPromoteEncryptedSourceMissingAndNoKeyStore(t *testing.T) {
	store := hgAStore(t)
	vault := t.TempDir()
	d := hgACompletedDownload(t, store, vault, "movie.mkv") // FilePath inside the encrypted mount
	b := local.NewBrowser([]config.ExternalMount{{Name: "Vault", Path: vault, Encrypt: true}})
	o := &promoteOpts{store: store, s: streamer.NewForTesting(), sharedDir: t.TempDir(), userID: 0, id: d.ID, b: b}
	// No key store wired: fail closed instead of reading ciphertext.
	if _, err := promotePreparePlan(o); err == nil {
		t.Fatal("encrypted source accepted without a key store")
	}
	b.SetCrypto(&memCrypto{root: vault, files: map[string][]byte{}})
	if _, err := promotePreparePlan(o); err == nil || !strings.Contains(err.Error(), "source file does not exist") {
		t.Fatalf("missing sealed source = %v", err)
	}
	if !o.crossesEncryption(d.FilePath, "/elsewhere") || (&promoteOpts{}).crossesEncryption(d.FilePath, "/x") {
		t.Fatal("crossesEncryption")
	}
}

func TestMovePromotePlanPlainFallback(t *testing.T) {
	src := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(src, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(src)
	dst := filepath.Join(t.TempDir(), "a.txt")
	if err := movePromotePlan(&promoteOpts{}, &promotePlan{d: &downloads.Download{}, src: src, dst: dst, srcInfo: st, files: 1, bytes: 1}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dst); err != nil {
		t.Fatal(err)
	}
}

// leakyCrypto fails every seal with an error carrying key-store detail and the
// protected on-disk path, as the real namespace may.
type leakyCrypto struct{ *memCrypto }

func (l leakyCrypto) SealFrom(context.Context, string, local.SealSource) error {
	return errors.New("vault: unwrap scope key 0xdeadbeef for " + l.root + "/Q2xpcA")
}

// Review 🟡: the downloads promote echoed crypto errors to the client and the
// Transfers dock.
func TestPromoteIntoEncryptedHidesCryptoErrors(t *testing.T) {
	store := hgAStore(t)
	vault := t.TempDir()
	d := hgACompletedDownload(t, store, t.TempDir(), "movie.mkv")
	b := local.NewBrowser([]config.ExternalMount{{Name: "Vault", Path: vault, Encrypt: true}})
	b.SetCrypto(leakyCrypto{&memCrypto{root: vault, files: map[string][]byte{}}})
	o := &promoteOpts{store: store, s: streamer.NewForTesting(), sharedDir: vault, userID: 0, id: d.ID, b: b}
	plan, err := promotePreparePlan(o)
	if err != nil {
		t.Fatal(err)
	}
	err = runPromotePlan(o, plan, nil)
	if err == nil || strings.Contains(err.Error(), "deadbeef") || strings.Contains(err.Error(), vault) {
		t.Fatalf("promote error = %v", err)
	}
	if _, serr := os.Stat(d.FilePath); serr != nil {
		t.Fatal("source lost after a failed seal")
	}
}
