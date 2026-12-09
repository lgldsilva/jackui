package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/vault"
)

func vaultDeps(t *testing.T, masterKey string, mounts ...config.ExternalMount) *appDeps {
	t.Helper()
	cfg := &config.Config{}
	cfg.AtRest.MasterKey = masterKey
	cfg.External.Mounts = mounts
	return &appDeps{db: dbtest.NewDB(t), cfg: cfg}
}

func testMasterKey(b byte) string {
	return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, vault.KeySize))
}

func TestBootVaultNoKeyNoScopesIsPlaintext(t *testing.T) {
	store, err := bootVault(context.Background(), vaultDeps(t, ""))
	if err != nil || store != nil {
		t.Fatalf("no key and no scopes must boot plaintext, got %v %v", store, err)
	}
}

func TestBootVaultReadyThenRefusesWithoutKey(t *testing.T) {
	media := config.ExternalMount{Name: "Media", Path: t.TempDir(), Encrypt: true}
	deps := vaultDeps(t, testMasterKey(7), media)
	store, err := bootVault(context.Background(), deps)
	if err != nil || store == nil {
		t.Fatalf("configured key must open the store: %v", err)
	}
	// Scopes are created on first use (a download or the migration runner).
	if _, _, err := store.Scope(context.Background(), "Media"); err != nil {
		t.Fatal(err)
	}
	// Operator drops the key (and the encrypted flag) but the scope is stored:
	// boot must refuse, naming the mount and the variable, never falling back.
	deps.cfg.AtRest.MasterKey = ""
	deps.cfg.External.Mounts = nil
	_, err = bootVault(context.Background(), deps)
	if err == nil || !strings.Contains(err.Error(), `"Media"`) || !strings.Contains(err.Error(), "JACKUI_ATREST_MASTER_KEY") {
		t.Fatalf("want an operator-facing refusal naming the mount and variable, got %v", err)
	}
}

func TestBootVaultBadKeyNeverEchoesIt(t *testing.T) {
	bad := "not-base64-secret-value"
	_, err := bootVault(context.Background(), vaultDeps(t, bad))
	if err == nil {
		t.Fatal("a malformed master key must fail boot")
	}
	if strings.Contains(err.Error(), bad) {
		t.Fatalf("error leaks the key: %v", err)
	}
}

func TestBootVaultWrongKeyForStoredScopeFails(t *testing.T) {
	media := config.ExternalMount{Name: "Media", Path: t.TempDir(), Encrypt: true}
	deps := vaultDeps(t, testMasterKey(1), media)
	store, err := bootVault(context.Background(), deps)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Scope(context.Background(), "Media"); err != nil {
		t.Fatal(err)
	}
	deps.cfg.AtRest.MasterKey = testMasterKey(2)
	if _, err := bootVault(context.Background(), deps); err == nil {
		t.Fatal("a different master key must not open the stored scopes")
	}
}

func TestBootVaultSkipsEdgeAndNoDB(t *testing.T) {
	if s, err := bootVault(context.Background(), &appDeps{cfg: &config.Config{}}); s != nil || err != nil {
		t.Fatalf("no DB: %v %v", s, err)
	}
	cfg := &config.Config{}
	cfg.Node.Role = config.NodeRoleEdge
	cfg.AtRest.MasterKey = "garbage"
	if s, err := bootVault(context.Background(), &appDeps{cfg: cfg}); s != nil || err != nil {
		t.Fatalf("edge: %v %v", s, err)
	}
}
