package vault

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"github.com/lgldsilva/jackui/internal/dbutil"
	"github.com/lgldsilva/jackui/internal/logging"
)

// Audit actions. They are stable strings: dashboards and log filters match on
// them.
const (
	AuditShareGrant     = "share.grant"
	AuditShareRevoke    = "share.revoke"
	AuditRotationStart  = "rotation.start"
	AuditRotationPause  = "rotation.pause"
	AuditRotationResume = "rotation.resume"
	AuditRotationDone   = "rotation.complete"
	AuditRotationFail   = "rotation.fail"
	AuditAdminRead      = "admin.read"
	AuditAdminWrite     = "admin.write"
)

// AuditEvent is one entry of the at-rest audit trail. It carries identifiers
// only: user ids, the mount name, the share/job id or item identity (hex). It
// never carries key material, content or plaintext paths.
type AuditEvent struct {
	ID           int64     `json:"id"`
	At           time.Time `json:"at"`
	Action       string    `json:"action"`
	ActorUserID  int64     `json:"actorUserId,omitempty"`
	MountName    string    `json:"mount,omitempty"`
	SubjectID    string    `json:"subjectId,omitempty"`
	TargetUserID int64     `json:"targetUserId,omitempty"`
	Detail       string    `json:"detail,omitempty"`
}

// Audit appends ev to the trail and mirrors it to the structured log. A
// failed insert is returned (and still logged): callers decide whether the
// audited action may proceed without its record.
func (s *Store) Audit(ctx context.Context, ev AuditEvent) error {
	logging.Audit(ctx, logging.Clean(ev.Action),
		slog.Int64("actor_user_id", ev.ActorUserID),
		slog.String("mount", logging.Clean(ev.MountName)),
		slog.String("subject_id", logging.Clean(ev.SubjectID)),
		slog.Int64("target_user_id", ev.TargetUserID),
		slog.String("detail", logging.Clean(ev.Detail)))
	_, err := s.db.ExecContext(ctx, dbutil.Rebind(`
		INSERT INTO atrest_audit (action, actor_user_id, mount_name, subject_id, target_user_id, detail)
		VALUES (?, ?, ?, ?, ?, ?)`),
		ev.Action, nullUser(ev.ActorUserID), ev.MountName, ev.SubjectID, nullUser(ev.TargetUserID), ev.Detail)
	if err != nil {
		return fmt.Errorf("vault: audit: %w", err)
	}
	return nil
}

// AuditTrail returns the newest events first, optionally for one mount.
// limit is clamped to [1, 500].
func (s *Store) AuditTrail(ctx context.Context, mount string, limit int) ([]AuditEvent, error) {
	limit = min(max(limit, 1), 500)
	rows, err := s.db.QueryContext(ctx, dbutil.Rebind(`
		SELECT id, at, action, COALESCE(actor_user_id, 0), mount_name, subject_id,
		       COALESCE(target_user_id, 0), detail
		FROM atrest_audit
		WHERE (? = '' OR mount_name = ?)
		ORDER BY id DESC
		LIMIT ?`), mount, mount, limit)
	if err != nil {
		return nil, fmt.Errorf("vault: audit trail: %w", err)
	}
	defer rows.Close()
	out := []AuditEvent{}
	for rows.Next() {
		var ev AuditEvent
		if err := rows.Scan(&ev.ID, &ev.At, &ev.Action, &ev.ActorUserID, &ev.MountName,
			&ev.SubjectID, &ev.TargetUserID, &ev.Detail); err != nil {
			return nil, fmt.Errorf("vault: scan audit: %w", err)
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// nullUser stores 0 (no user, e.g. a system job) as NULL so the foreign key
// holds.
func nullUser(id int64) sql.NullInt64 {
	return sql.NullInt64{Int64: id, Valid: id > 0}
}
