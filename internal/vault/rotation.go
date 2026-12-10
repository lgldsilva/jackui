package vault

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

// ErrNoRotation reports a key request for a mount that is not rotating.
var ErrNoRotation = errors.New("vault: no rotation in progress for the mount")

// BeginRotation starts (or restarts) the scope-key rotation of a mount: it
// creates the next scope key — or keeps the one a previous, unfinished run
// already started writing with — and puts the rotation job in the running
// state with no owner, for a runner to lease. A rotation already running or
// paused is ErrJobActive; a failed one is restarted from where it stopped.
func (s *Store) BeginRotation(ctx context.Context, mountName string) (Job, error) {
	var jobID string
	err := s.inTx(ctx, func(tx *dbutil.Tx) error {
		scopeID, hasNext, err := lockScope(ctx, tx, mountName)
		if err != nil {
			return err
		}
		if err := refuseActiveRotation(ctx, tx, scopeID); err != nil {
			return err
		}
		if err := refuseRunningMigration(ctx, tx, scopeID); err != nil {
			return err
		}
		if !hasNext {
			if err := s.storeNextKey(ctx, tx, scopeID, mountName); err != nil {
				return err
			}
		}
		jobID, err = upsertRotationJob(ctx, tx, scopeID)
		return err
	})
	if err != nil {
		return Job{}, err
	}
	return s.Job(ctx, jobID)
}

// lockScope locks the scope row for the transaction.
func lockScope(ctx context.Context, tx *dbutil.Tx, mountName string) (scopeID string, hasNext bool, err error) {
	err = tx.QueryRowContext(ctx, dbutil.Rebind(`
		SELECT id, key_sealed_next IS NOT NULL FROM atrest_scopes WHERE mount_name = ? FOR UPDATE`),
		mountName).Scan(&scopeID, &hasNext)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, ErrScopeMissing
	}
	return scopeID, hasNext, err
}

// refuseActiveRotation refuses a second runner while one is running or paused.
func refuseActiveRotation(ctx context.Context, tx *dbutil.Tx, scopeID string) error {
	var state string
	err := tx.QueryRowContext(ctx, dbutil.Rebind(
		`SELECT state FROM atrest_jobs WHERE kind = ? AND scope_id = ?`), JobRotation, scopeID).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if state == JobRunning || state == JobPaused {
		return ErrJobActive
	}
	return nil
}

// storeNextKey generates the next scope key and stores it sealed.
func (s *Store) storeNextKey(ctx context.Context, tx *dbutil.Tx, scopeID, mountName string) error {
	key, err := NewScopeKey()
	if err != nil {
		return err
	}
	defer clear(key)
	sealed, err := s.mk.SealScopeKey(mountName, key)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, dbutil.Rebind(
		`UPDATE atrest_scopes SET key_sealed_next = ? WHERE id = ?`), sealed, scopeID)
	return err
}

// upsertRotationJob (re)creates the scope's rotation job row as running.
func upsertRotationJob(ctx context.Context, tx *dbutil.Tx, scopeID string) (string, error) {
	id, err := newJobID()
	if err != nil {
		return "", err
	}
	err = tx.QueryRowContext(ctx, dbutil.Rebind(`
		INSERT INTO atrest_jobs (id, kind, scope_id, state, started_at) VALUES (?, ?, ?, 'running', now())
		ON CONFLICT (kind, scope_id) DO UPDATE SET
			state = 'running', last_error = NULL, owner_instance = NULL, lease_until = NULL,
			files_done = CASE WHEN atrest_jobs.state = 'failed' THEN atrest_jobs.files_done ELSE 0 END,
			started_at = now(), updated_at = now()
		RETURNING id`), id, JobRotation, scopeID).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("vault: rotation job: %w", err)
	}
	return id, nil
}

// RotationKeys returns the current and the next scope key of a rotating
// mount. Callers must clear both when done and never log or persist them.
func (s *Store) RotationKeys(ctx context.Context, mountName string) (current, next []byte, err error) {
	var sealed, sealedNext []byte
	err = s.db.QueryRowContext(ctx, dbutil.Rebind(
		`SELECT key_sealed, key_sealed_next FROM atrest_scopes WHERE mount_name = ?`), mountName).
		Scan(&sealed, &sealedNext)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrScopeMissing
	}
	if err != nil {
		return nil, nil, err
	}
	if sealedNext == nil {
		return nil, nil, ErrNoRotation
	}
	if current, err = s.mk.OpenScopeKey(mountName, sealed); err != nil {
		return nil, nil, err
	}
	if next, err = s.mk.OpenScopeKey(mountName, sealedNext); err != nil {
		clear(current)
		return nil, nil, err
	}
	return current, next, nil
}

// CompleteRotation makes the next key current, invalidating the old one, and
// rewraps every recipient's copy under it, in one transaction that also marks
// the job completed. Only the lease owner may complete it; the caller must have
// rewritten the whole tree first.
func (s *Store) CompleteRotation(ctx context.Context, jobID, owner string) error {
	j, err := s.Job(ctx, jobID)
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(tx *dbutil.Tx) error {
		if _, _, err := lockScope(ctx, tx, j.MountName); err != nil {
			return err
		}
		next, err := s.promoteNextKey(ctx, tx, j)
		if err != nil {
			return err
		}
		defer clear(next)
		if err := rewrapRecipients(ctx, tx, j.ScopeID, next); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, dbutil.Rebind(`
			UPDATE atrest_jobs SET state = 'completed', last_error = NULL, owner_instance = NULL,
			       lease_until = NULL, files_done = files_total, updated_at = now()
			WHERE id = ? AND owner_instance = ?`), jobID, owner)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrLeaseLost
		}
		return nil
	})
}

// promoteNextKey swaps key_sealed_next into key_sealed and returns the key.
func (s *Store) promoteNextKey(ctx context.Context, tx *dbutil.Tx, j Job) ([]byte, error) {
	var sealedNext []byte
	if err := tx.QueryRowContext(ctx, dbutil.Rebind(
		`SELECT key_sealed_next FROM atrest_scopes WHERE id = ?`), j.ScopeID).Scan(&sealedNext); err != nil {
		return nil, err
	}
	if sealedNext == nil {
		return nil, ErrNoRotation
	}
	next, err := s.mk.OpenScopeKey(j.MountName, sealedNext)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, dbutil.Rebind(`
		UPDATE atrest_scopes SET key_sealed = key_sealed_next, key_sealed_next = NULL, rotated_at = now()
		WHERE id = ?`), j.ScopeID); err != nil {
		clear(next)
		return nil, err
	}
	return next, nil
}

// rewrapRecipients re-seals the scope key for every recipient of the scope.
func rewrapRecipients(ctx context.Context, tx *dbutil.Tx, scopeID string, key []byte) error {
	wraps, err := recipientWraps(ctx, tx, scopeID, key)
	if err != nil {
		return err
	}
	for _, w := range wraps {
		if _, err := tx.ExecContext(ctx, dbutil.Rebind(
			`UPDATE atrest_recipients SET wrapped_key = ? WHERE scope_id = ? AND user_id = ?`),
			w.wrapped, scopeID, w.user); err != nil {
			return err
		}
	}
	return nil
}

type recipientWrap struct {
	user    int64
	wrapped []byte
}

// recipientWraps seals key for every recipient of the scope (read fully
// before any UPDATE: one open cursor per transaction).
func recipientWraps(ctx context.Context, tx *dbutil.Tx, scopeID string, key []byte) (wraps []recipientWrap, err error) {
	rows, err := tx.QueryContext(ctx, dbutil.Rebind(`
		SELECT r.user_id, u.public_key FROM atrest_recipients r
		JOIN atrest_users u ON u.user_id = r.user_id WHERE r.scope_id = ?`), scopeID)
	if err != nil {
		return nil, err
	}
	defer func() {
		if cerr := rows.Close(); err == nil {
			err = cerr
		}
	}()
	for rows.Next() {
		var user int64
		var pub []byte
		if err := rows.Scan(&user, &pub); err != nil {
			return nil, err
		}
		if len(pub) != KeySize {
			return nil, fmt.Errorf("vault: user %d has a %d-byte public key", user, len(pub))
		}
		w, err := WrapForRecipient([KeySize]byte(pub), key)
		if err != nil {
			return nil, err
		}
		wraps = append(wraps, recipientWrap{user, w})
	}
	return wraps, rows.Err()
}
