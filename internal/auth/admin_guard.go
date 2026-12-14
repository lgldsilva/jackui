package auth

import (
	"context"
	"database/sql"
	"errors"
)

// ErrLastAdmin refuses a change that would leave no active administrator who
// still holds the admin operation.
var ErrLastAdmin = errors.New("at least one active administrator must remain")

// PolicyLockSQL serializes every change that can remove an administrator
// (status, deletion, access exceptions, policy activation) across nodes.
const PolicyLockSQL = `SELECT pg_advisory_xact_lock(hashtext('jackui.access_policy'))`

// RowQuerier is satisfied by *sql.DB, *sql.Tx and the rebinding wrappers.
type RowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// OtherActiveAdmins counts active administrators other than exclude. An
// admin-blocking exception only counts when the policy is active or when the
// caller asks for the post-activation view (asActive). Call it under
// PolicyLockSQL so two concurrent removals can't both see "one more left".
func OtherActiveAdmins(ctx context.Context, q RowQuerier, exclude int, asActive bool) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM users u LEFT JOIN user_permissions p ON p.user_id = u.id
		WHERE u.id <> $1 AND u.id <> 0 AND u.role = 'admin' AND u.status IN ('active', '')
		AND (NOT ($2::boolean OR COALESCE((SELECT active FROM access_policy WHERE id = 1), false))
		     OR COALESCE(p.overrides -> 'admin', 'true'::jsonb) <> 'false'::jsonb)`, exclude, asActive).Scan(&n)
	return n, err
}

// withAdminGuard runs change in a transaction that refuses to remove the last
// effective administrator (target is an active admin and no other remains).
func (s *Store) withAdminGuard(ctx context.Context, target int, change func(q dbQuerier) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, PolicyLockSQL); err != nil {
		return err
	}
	var role, status string
	err = tx.QueryRowContext(ctx, `SELECT role, status FROM users WHERE id = ?`, target).Scan(&role, &status)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if Role(role) == RoleAdmin && (Status(status) == StatusActive || Status(status) == StatusLegacyActive) {
		n, err := OtherActiveAdmins(ctx, tx, target, false)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrLastAdmin
		}
	}
	if err := change(tx); err != nil {
		return err
	}
	return tx.Commit()
}
