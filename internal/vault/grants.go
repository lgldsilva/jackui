package vault

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

// GrantShare records a share and wraps the mount's scope key for the
// recipient, in one transaction. Media is never touched: granting is a row and
// a 32-byte wrap. Re-granting an item to the same recipient re-activates the
// existing row (revoked or not) with the new rights, so there is at most one
// share per (item, recipient).
func (s *Store) GrantShare(ctx context.Context, in NewShare) (ShareRecord, error) {
	if err := in.validate(); err != nil {
		return ShareRecord{}, err
	}
	pub, err := s.recipientPublic(ctx, in.RecipientUserID)
	if err != nil {
		return ShareRecord{}, err
	}
	shareID, err := newShareID()
	if err != nil {
		return ShareRecord{}, err
	}
	err = s.inTx(ctx, func(tx *dbutil.Tx) error {
		// The scope row lock serializes with BeginRotation/CompleteRotation:
		// the wrap is always of the key that is current when this commits.
		wrapped, err := s.wrapUnderLock(ctx, tx, in.Scope, pub)
		if err != nil {
			return err
		}
		if err := lockWrap(ctx, tx, in.Scope.ID, in.RecipientUserID); err != nil {
			return err
		}
		if shareID, err = upsertShare(ctx, tx, shareID, in); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, dbutil.Rebind(`
			INSERT INTO atrest_recipients (scope_id, user_id, wrapped_key) VALUES (?, ?, ?)
			ON CONFLICT (scope_id, user_id) DO UPDATE SET wrapped_key = EXCLUDED.wrapped_key`),
			in.Scope.ID, in.RecipientUserID, wrapped); err != nil {
			return fmt.Errorf("vault: wrap for recipient: %w", err)
		}
		return nil
	})
	if err != nil {
		return ShareRecord{}, err
	}
	return s.Share(ctx, shareID)
}

// recipientPublic returns the recipient's public key, creating their identity
// on first use. The private half is wiped at once: granting never needs it.
func (s *Store) recipientPublic(ctx context.Context, recipient int64) ([KeySize]byte, error) {
	id, err := s.Identity(ctx, recipient)
	if err != nil {
		return [KeySize]byte{}, err
	}
	clear(id.Private[:])
	return id.Public, nil
}

// wrapUnderLock row-locks want's scope (re-read by mount name, so a caller
// cannot pair a scope id with another mount's key) and seals its current key
// for pub.
func (s *Store) wrapUnderLock(ctx context.Context, tx *dbutil.Tx, want Scope, pub [KeySize]byte) ([]byte, error) {
	var scopeID string
	var sealed []byte
	err := tx.QueryRowContext(ctx, dbutil.Rebind(
		`SELECT id, key_sealed FROM atrest_scopes WHERE mount_name = ? FOR UPDATE`),
		want.MountName).Scan(&scopeID, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrScopeMissing
	}
	if err != nil {
		return nil, err
	}
	if scopeID != want.ID {
		return nil, fmt.Errorf("%w: scope does not belong to mount %q", ErrShareInvalid, want.MountName)
	}
	key, err := s.mk.OpenScopeKey(want.MountName, sealed)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	return WrapForRecipient(pub, key)
}

// upsertShare inserts the share or re-activates the existing (item, recipient)
// row, returning the id that won.
func upsertShare(ctx context.Context, tx *dbutil.Tx, id string, in NewShare) (string, error) {
	err := tx.QueryRowContext(ctx, dbutil.Rebind(`
		INSERT INTO atrest_shares (id, scope_id, owner_user_id, item_kind, item_id, mount_path, recipient_user_id, can_write)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (scope_id, item_id, recipient_user_id) DO UPDATE SET
			owner_user_id = EXCLUDED.owner_user_id,
			item_kind     = EXCLUDED.item_kind,
			mount_path    = EXCLUDED.mount_path,
			can_write     = EXCLUDED.can_write,
			created_at    = CASE WHEN atrest_shares.revoked_at IS NULL THEN atrest_shares.created_at ELSE now() END,
			revoked_at    = NULL
		RETURNING id`),
		id, in.Scope.ID, in.OwnerUserID, in.ItemKind, in.ItemID[:], in.MountPath,
		in.RecipientUserID, in.CanWrite).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("vault: store share: %w", err)
	}
	return id, nil
}

// RevokeShare marks a share revoked (the row stays, for audit) and drops the
// recipient's scope-key wrap when no other active share in that scope still
// needs it. Access checks refuse the recipient from the next request on; the
// wrap removal is the cryptographic step and rewrites no media. Revoking an
// already revoked share is a no-op that returns the record.
func (s *Store) RevokeShare(ctx context.Context, id string) (ShareRecord, error) {
	rec, err := s.Share(ctx, id)
	if err != nil {
		return ShareRecord{}, err
	}
	if rec.Revoked {
		return rec, nil
	}
	err = s.inTx(ctx, func(tx *dbutil.Tx) error {
		if err := lockWrap(ctx, tx, rec.ScopeID, rec.RecipientUserID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, dbutil.Rebind(
			`UPDATE atrest_shares SET revoked_at = now() WHERE id = ? AND revoked_at IS NULL`), id); err != nil {
			return fmt.Errorf("vault: revoke share: %w", err)
		}
		_, err := tx.ExecContext(ctx, dbutil.Rebind(`
			DELETE FROM atrest_recipients r
			WHERE r.scope_id = ? AND r.user_id = ?
			  AND NOT EXISTS (SELECT 1 FROM atrest_shares s
			                  WHERE s.scope_id = r.scope_id AND s.recipient_user_id = r.user_id
			                    AND s.revoked_at IS NULL)`), rec.ScopeID, rec.RecipientUserID)
		if err != nil {
			return fmt.Errorf("vault: drop recipient wrap: %w", err)
		}
		return nil
	})
	if err != nil {
		return ShareRecord{}, err
	}
	return s.Share(ctx, id)
}

// lockWrap serializes grant and revoke for one (scope, recipient), so a revoke
// can never drop the wrap a concurrent grant just made necessary.
func lockWrap(ctx context.Context, tx *dbutil.Tx, scopeID string, userID int64) error {
	key := "atrest-wrap:" + scopeID + ":" + strconv.FormatInt(userID, 10)
	if _, err := tx.ExecContext(ctx, dbutil.Rebind(
		`SELECT pg_advisory_xact_lock(hashtextextended(?, 0))`), key); err != nil {
		return fmt.Errorf("vault: lock recipient wrap: %w", err)
	}
	return nil
}

// inTx runs fn in a transaction, committing on success.
func (s *Store) inTx(ctx context.Context, fn func(tx *dbutil.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("vault: begin: %w", err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("vault: commit: %w", err)
	}
	return nil
}

// newShareID returns a random share identifier.
func newShareID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("vault: share id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}
