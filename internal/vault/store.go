package vault

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

// ErrScopeOrphan reports a stored mount scope that is no longer configured as
// encrypted. Booting through it would hide the files: the mount would be
// browsed as plaintext while its content is ciphertext (spec FR-003/FR-018).
var ErrScopeOrphan = errors.New("vault: mount has encrypted data but is not configured as encrypted")

// Scope is one encrypted mount's persisted identity.
type Scope struct {
	ID        string
	MountName string
}

// Store persists key envelopes and mount scopes. It owns the master key, so it
// is constructed once at boot from JACKUI_ATREST_MASTER_KEY and never from a
// request.
type Store struct {
	db *dbutil.DB
	mk MasterKey
}

// NewStore wires the store onto the shared pool.
func NewStore(pool *sql.DB, mk MasterKey) (*Store, error) {
	if pool == nil {
		return nil, errors.New("vault: nil database pool")
	}
	return &Store{db: dbutil.Wrap(pool), mk: mk}, nil
}

// Identity returns the user's key pair, creating it on first use. Creation is
// insert-on-conflict + re-select, so two concurrent callers converge on the row
// that won.
func (s *Store) Identity(ctx context.Context, userID int64) (*Identity, error) {
	pub, sealed, err := s.identityRow(ctx, userID)
	if err == nil {
		return s.mk.OpenIdentity(userID, pub, sealed)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	id, err := NewIdentity()
	if err != nil {
		return nil, err
	}
	sealed, err = s.mk.SealIdentity(userID, id)
	if err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx, dbutil.Rebind(`
		INSERT INTO atrest_users (user_id, public_key, private_sealed) VALUES (?, ?, ?)
		ON CONFLICT (user_id) DO NOTHING`), userID, id.Public[:], sealed); err != nil {
		return nil, fmt.Errorf("vault: create identity: %w", err)
	}
	pub, sealed, err = s.identityRow(ctx, userID)
	if err != nil {
		return nil, err
	}
	return s.mk.OpenIdentity(userID, pub, sealed)
}

// identityRow reads one user's stored envelope.
func (s *Store) identityRow(ctx context.Context, userID int64) (pub, sealed []byte, err error) {
	err = s.db.QueryRowContext(ctx, dbutil.Rebind(
		`SELECT public_key, private_sealed FROM atrest_users WHERE user_id = ?`), userID).Scan(&pub, &sealed)
	return pub, sealed, err
}

// Scope returns the mount's scope, creating it on first use. The returned key
// is the live scope key; callers must not persist or log it.
func (s *Store) Scope(ctx context.Context, mountName string) (Scope, []byte, error) {
	sc, sealed, err := s.scopeRow(ctx, mountName)
	if err == nil {
		key, oerr := s.mk.OpenScopeKey(mountName, sealed)
		return sc, key, oerr
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Scope{}, nil, err
	}
	key, err := NewScopeKey()
	if err != nil {
		return Scope{}, nil, err
	}
	sealed, err = s.mk.SealScopeKey(mountName, key)
	if err != nil {
		return Scope{}, nil, err
	}
	scopeID, err := newScopeID()
	if err != nil {
		return Scope{}, nil, err
	}
	if _, err := s.db.ExecContext(ctx, dbutil.Rebind(`
		INSERT INTO atrest_scopes (id, mount_name, key_sealed) VALUES (?, ?, ?)
		ON CONFLICT (mount_name) DO NOTHING`), scopeID, mountName, sealed); err != nil {
		return Scope{}, nil, fmt.Errorf("vault: create scope: %w", err)
	}
	sc, sealed, err = s.scopeRow(ctx, mountName)
	if err != nil {
		return Scope{}, nil, err
	}
	key, err = s.mk.OpenScopeKey(mountName, sealed)
	return sc, key, err
}

// ErrScopeMissing reports a mount that has no persisted scope yet (nothing was
// ever encrypted on it, so nothing can be shared there either).
var ErrScopeMissing = errors.New("vault: mount has no encryption scope yet")

// ScopeOf returns the mount's persisted scope WITHOUT opening its key, for
// callers that only need the scope id (share lookups, job rows).
func (s *Store) ScopeOf(ctx context.Context, mountName string) (Scope, error) {
	sc, _, err := s.scopeRow(ctx, mountName)
	if errors.Is(err, sql.ErrNoRows) {
		return Scope{}, ErrScopeMissing
	}
	return sc, err
}

// scopeRow reads one mount's scope row.
func (s *Store) scopeRow(ctx context.Context, mountName string) (Scope, []byte, error) {
	var sc Scope
	var sealed []byte
	err := s.db.QueryRowContext(ctx, dbutil.Rebind(
		`SELECT id, mount_name, key_sealed FROM atrest_scopes WHERE mount_name = ?`), mountName).
		Scan(&sc.ID, &sc.MountName, &sealed)
	return sc, sealed, err
}

// Grant wraps the scope key for a user, replacing any previous wrap (rotation
// uses the same call). It never rewrites media.
func (s *Store) Grant(ctx context.Context, scope Scope, scopeKey []byte, userID int64) error {
	id, err := s.Identity(ctx, userID)
	if err != nil {
		return err
	}
	wrapped, err := WrapForRecipient(id.Public, scopeKey)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, dbutil.Rebind(`
		INSERT INTO atrest_recipients (scope_id, user_id, wrapped_key) VALUES (?, ?, ?)
		ON CONFLICT (scope_id, user_id) DO UPDATE SET wrapped_key = EXCLUDED.wrapped_key`),
		scope.ID, userID, wrapped); err != nil {
		return fmt.Errorf("vault: grant: %w", err)
	}
	return nil
}

// Revoke removes a user's wrap. Access checks already refuse the user; this is
// the cryptographic step.
func (s *Store) Revoke(ctx context.Context, scopeID string, userID int64) error {
	if _, err := s.db.ExecContext(ctx, dbutil.Rebind(
		`DELETE FROM atrest_recipients WHERE scope_id = ? AND user_id = ?`), scopeID, userID); err != nil {
		return fmt.Errorf("vault: revoke: %w", err)
	}
	return nil
}

// Recipients lists the users holding a wrap for the scope.
func (s *Store) Recipients(ctx context.Context, scopeID string) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, dbutil.Rebind(
		`SELECT user_id FROM atrest_recipients WHERE scope_id = ? ORDER BY user_id`), scopeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// RecipientWrap returns the stored wrap, for tests and the recovery tool.
func (s *Store) RecipientWrap(ctx context.Context, scopeID string, userID int64) ([]byte, error) {
	var wrapped []byte
	err := s.db.QueryRowContext(ctx, dbutil.Rebind(
		`SELECT wrapped_key FROM atrest_recipients WHERE scope_id = ? AND user_id = ?`), scopeID, userID).Scan(&wrapped)
	return wrapped, err
}

// ScopeMounts lists every mount that has a persisted scope.
func (s *Store) ScopeMounts(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT mount_name FROM atrest_scopes ORDER BY mount_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// BootCheck refuses an orphan scope (a mount with encrypted data that is no
// longer marked encrypted), so a config edit or a dropped
// JACKUI_ENCRYPTED_MOUNTS cannot silently serve ciphertext as a plaintext mount.
// It also proves the master key opens every stored scope. It never creates
// scopes: doing so at boot made toggling the flag back before any data was
// encrypted permanently un-bootable.
func (s *Store) BootCheck(ctx context.Context, encryptedMounts []string) error {
	stored, err := s.ScopeMounts(ctx)
	if err != nil {
		return err
	}
	configured := make(map[string]bool, len(encryptedMounts))
	for _, name := range encryptedMounts {
		configured[name] = true
	}
	for _, name := range stored {
		if !configured[name] {
			return fmt.Errorf("%w: mount %q; migrate it back to plaintext or keep it marked encrypted", ErrScopeOrphan, name)
		}
		if err := s.checkScopeOpens(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

// checkScopeOpens proves the master key opens a stored scope key, so a changed
// or mistyped JACKUI_ATREST_MASTER_KEY stops the boot with one clear error
// instead of failing every encrypted read afterwards.
func (s *Store) checkScopeOpens(ctx context.Context, name string) error {
	_, sealed, err := s.scopeRow(ctx, name)
	if err != nil {
		return fmt.Errorf("vault: read scope of mount %q: %w", name, err)
	}
	key, err := s.mk.OpenScopeKey(name, sealed)
	if err != nil {
		return fmt.Errorf("%w: it does not open the stored key of mount %q (was JACKUI_ATREST_MASTER_KEY changed?)", ErrMasterKey, name)
	}
	clear(key)
	return nil
}

// newScopeID returns a random identifier for a scope row. A failure is fatal to
// the caller: an empty id would collide with another scope.
func newScopeID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("vault: scope id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}
