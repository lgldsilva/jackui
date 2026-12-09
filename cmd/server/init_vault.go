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
	defer cancel()
	if !deps.cfg.AtRest.Configured() {
		refuseOrphanScopesWithoutKey(ctx, deps.db)
		return
	}
	raw, err := deps.cfg.AtRest.Key()
	if err != nil {
		log.Fatalf("at-rest: %v", err)
	}
	mk, err := vault.NewMasterKey(raw)
	if err != nil {
		log.Fatalf("at-rest: %v", err)
	}
	store, err := vault.NewStore(deps.db, mk)
	if err != nil {
		log.Fatalf("at-rest: %v", err)
	}
	if err := store.BootCheck(ctx, deps.cfg.EncryptedMountNames()); err != nil {
		log.Fatalf("at-rest: %v", err)
	}
	deps.vaultStore = store
	if n := len(deps.cfg.EncryptedMountNames()); n > 0 {
		log.Printf("At-rest encryption: %d encrypted mount(s) ready", n)
	}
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
