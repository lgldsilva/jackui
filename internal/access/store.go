package access

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/dbutil"
)

// Errors the HTTP layer maps to status codes.
var (
	ErrStale     = errors.New("stale version")
	ErrNotFound  = errors.New("account not found")
	ErrLastAdmin = auth.ErrLastAdmin
)

// View is the permission contract: {role, version, active, permissions, overrides}.
type View struct {
	Role        auth.Role       `json:"role"`
	Version     int64           `json:"version"`
	Active      bool            `json:"active"`
	Permissions map[string]bool `json:"permissions"`
	Overrides   map[string]bool `json:"overrides"`
}

// ViewFor reads one account's permissions (fresh, no cache). device narrows the
// result to what a paired-device session gets.
func (s *Service) ViewFor(ctx context.Context, uid int, device bool) (View, error) {
	db := dbutil.ReaderFrom(ctx, s.DB)
	st, err := readState(ctx, db)
	if err != nil {
		return View{}, err
	}
	e, err := loadSubject(ctx, db, uid)
	if err != nil {
		return View{}, err
	}
	if e.subject.Status == "missing" {
		return View{}, ErrNotFound
	}
	sub := e.subject
	sub.Device = device
	ov := sub.Overrides
	if ov == nil {
		ov = map[string]bool{}
	}
	return View{Role: sub.Role, Version: e.version, Active: st.Active, Permissions: Effective(sub, st.Active), Overrides: ov}, nil
}

// lockPolicy serializes every policy write (exceptions, activation, role-guard)
// on one advisory lock, so two admins can't both pass the last-admin check.
func lockPolicy(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, auth.PolicyLockSQL); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO access_policy (id) VALUES (1) ON CONFLICT (id) DO NOTHING`)
	return err
}

func bumpPolicy(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `UPDATE access_policy SET version = version + 1 WHERE id = 1`)
	return err
}

// Audit is one recorded event. Ref holds a safe reference only.
type Audit struct {
	Actor, Subject int
	Operation      string
	Ref, Result    string
	Reason         string
}

func writeAudit(ctx context.Context, tx *sql.Tx, a Audit) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO access_audit (actor_id, subject_id, operation, ref, result, reason)
		VALUES ($1, NULLIF($2, 0), $3, $4, $5, $6)`, a.Actor, a.Subject, a.Operation, a.Ref, a.Result, a.Reason)
	return err
}

// SetOverrides replaces an account's exceptions when version matches the one the
// editor reviewed (0 = never edited). The change, the policy bump and the audit
// commit together.
func (s *Service) SetOverrides(ctx context.Context, actor, uid int, overrides map[string]bool, version int64) (int64, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockPolicy(ctx, tx); err != nil {
		return 0, err
	}
	e, err := loadSubject(ctx, tx, uid)
	if err != nil {
		return 0, err
	}
	if e.subject.Status == "missing" || uid == 0 {
		return 0, ErrNotFound
	}
	if e.version != version {
		return 0, ErrStale
	}
	if v, ok := overrides[Admin]; ok && !v && e.subject.Role == auth.RoleAdmin {
		if err := ensureOtherAdmin(ctx, tx, uid); err != nil {
			return 0, err
		}
	}
	raw, err := json.Marshal(overrides)
	if err != nil {
		return 0, err
	}
	next := version + 1
	if _, err := tx.ExecContext(ctx, `INSERT INTO user_permissions (user_id, overrides, version, updated_at, updated_by)
		VALUES ($1, $2::jsonb, $3, now(), $4)
		ON CONFLICT (user_id) DO UPDATE SET overrides = EXCLUDED.overrides, version = EXCLUDED.version,
		updated_at = now(), updated_by = EXCLUDED.updated_by`, uid, string(raw), next, actor); err != nil {
		return 0, err
	}
	if err := bumpPolicy(ctx, tx); err != nil {
		return 0, err
	}
	if err := writeAudit(ctx, tx, Audit{Actor: actor, Subject: uid, Operation: "permissions.update",
		Ref: overridesRef(overrides), Result: "ok"}); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.Invalidate()
	return next, nil
}

// ensureOtherAdmin refuses a change that would leave no active administrator
// still holding the admin operation. Runs under lockPolicy.
func ensureOtherAdmin(ctx context.Context, tx *sql.Tx, uid int) error {
	// Exceptions saved now bite on activation: judge them as if active.
	n, err := auth.OtherActiveAdmins(ctx, tx, uid, true)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrLastAdmin
	}
	return nil
}

// overridesRef renders the exceptions as a short, secret-free reference.
func overridesRef(m map[string]bool) string {
	out := ""
	for _, k := range Keys {
		if v, ok := m[k]; ok {
			if out != "" {
				out += ","
			}
			out += fmt.Sprintf("%s=%t", k, v)
		}
	}
	return out
}
