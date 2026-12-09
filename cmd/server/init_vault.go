package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"time"

	"github.com/lgldsilva/jackui/internal/vault"
)

// initVaultStore wires the at-rest key store and enforces the boot invariants
// of encrypted mounts:
//
//   - every configured encrypted mount has a persisted scope;
//   - no persisted scope is left unconfigured (that would browse ciphertext as a
//     plaintext mount after a config edit or a dropped JACKUI_ENCRYPTED_MOUNTS);
//   - encrypted data with no master key is fatal, never a plaintext fallback.
//
// Edges never hold keys (they relay), and their pool may be a read-only standby,
// so only the primary runs this.
func initVaultStore(deps *appDeps) {
	if deps.db == nil || deps.cfg.IsEdge() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	if !deps.cfg.AtRest.Configured() {
		refuseOrphanScopesWithoutKey(ctx, deps.db)
		cancel()
		return
	}
	store, err := openVaultStore(ctx, deps)
	// Cancel before any log.Fatalf: os.Exit would skip a deferred cancel.
	cancel()
	if err != nil {
		log.Fatalf("at-rest: %v", err)
	}
	deps.vaultStore = store
	if n := len(deps.cfg.EncryptedMountNames()); n > 0 {
		log.Printf("At-rest encryption: %d encrypted mount(s) ready", n)
	}
}

// openVaultStore builds the key store from the configured master key and runs
// its boot check against the configured encrypted mounts.
func openVaultStore(ctx context.Context, deps *appDeps) (*vault.Store, error) {
	raw, err := deps.cfg.AtRest.Key()
	if err != nil {
		return nil, err
	}
	mk, err := vault.NewMasterKey(raw)
	if err != nil {
		return nil, err
	}
	store, err := vault.NewStore(deps.db, mk)
	if err != nil {
		return nil, err
	}
	if err := store.BootCheck(ctx, deps.cfg.EncryptedMountNames()); err != nil {
		return nil, err
	}
	return store, nil
}

// refuseOrphanScopesWithoutKey fails closed when the database holds encrypted
// scopes but no master key is configured.
func refuseOrphanScopesWithoutKey(ctx context.Context, db *sql.DB) {
	var name string
	err := db.QueryRowContext(ctx, `SELECT mount_name FROM atrest_scopes ORDER BY mount_name LIMIT 1`).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err != nil {
		log.Fatalf("at-rest: cannot read stored scopes: %v", err)
	}
	log.Fatalf("at-rest: mount %q has encrypted data but JACKUI_ATREST_MASTER_KEY is not set", name)
}
