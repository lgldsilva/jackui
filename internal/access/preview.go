package access

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/dbutil"
)

// PreviewUser is one account's difference between the legacy rules and the
// activated policy. Changes use stable codes "<key>:on" / "<key>:off".
type PreviewUser struct {
	ID       int       `json:"id"`
	Username string    `json:"username"`
	Role     auth.Role `json:"role"`
	Status   string    `json:"status"`
	Changes  []string  `json:"changes"`
}

// Preview is what an admin reviews before activation; Digest binds activation
// to exactly this content.
type Preview struct {
	Digest string        `json:"digest"`
	Active bool          `json:"active"`
	Users  []PreviewUser `json:"users"`
}

type rowsQuerier interface {
	querier
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func buildPreview(ctx context.Context, q rowsQuerier) (Preview, error) {
	st, err := readState(ctx, q)
	if err != nil {
		return Preview{}, err
	}
	rows, err := q.QueryContext(ctx, `SELECT u.id, u.username, u.role, u.status, COALESCE(p.overrides, '{}'::jsonb)
		FROM users u LEFT JOIN user_permissions p ON p.user_id = u.id WHERE u.id <> 0 ORDER BY u.id`)
	if err != nil {
		return Preview{}, err
	}
	defer rows.Close()
	p := Preview{Active: st.Active, Users: []PreviewUser{}}
	for rows.Next() {
		var u PreviewUser
		var raw []byte
		sub := Subject{}
		if err := rows.Scan(&u.ID, &u.Username, &u.Role, &u.Status, &raw); err != nil {
			return Preview{}, err
		}
		if err := decodeOverrides(raw, &sub.Overrides); err != nil {
			return Preview{}, err
		}
		sub.Role, sub.Status = u.Role, auth.Status(u.Status)
		u.Changes = diff(Effective(sub, false), Effective(sub, true))
		p.Users = append(p.Users, u)
	}
	if err := rows.Err(); err != nil {
		return Preview{}, err
	}
	p.Digest = digest(st, p.Users)
	return p, nil
}

func diff(before, after map[string]bool) []string {
	out := []string{}
	for _, k := range Keys {
		if before[k] != after[k] {
			if after[k] {
				out = append(out, k+":on")
			} else {
				out = append(out, k+":off")
			}
		}
	}
	return out
}

// digest covers the policy version, every account's profile, status and
// exceptions, and the resulting changes: any edit after the review moves it.
func digest(st State, users []PreviewUser) string {
	raw, _ := json.Marshal(struct {
		Version int64         `json:"v"`
		Active  bool          `json:"a"`
		Users   []PreviewUser `json:"u"`
	}{st.Version, st.Active, users})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Preview computes the per-account comparison.
func (s *Service) Preview(ctx context.Context) (Preview, error) {
	return buildPreview(ctx, s.DB)
}

// Activate switches the new policy on only when the reviewed digest still
// matches a preview recomputed inside the same transaction.
func (s *Service) Activate(ctx context.Context, actor int, reviewed string) error {
	return s.setActive(ctx, actor, reviewed, true)
}

// Deactivate returns to the legacy rules (needed before any rollback of 0037).
func (s *Service) Deactivate(ctx context.Context, actor int) error {
	return s.setActive(ctx, actor, "", false)
}

func (s *Service) setActive(ctx context.Context, actor int, reviewed string, on bool) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockPolicy(ctx, tx); err != nil {
		return err
	}
	op, ref := "permissions.deactivate", ""
	if on {
		p, err := buildPreview(ctx, tx)
		if err != nil {
			return err
		}
		if p.Active || reviewed == "" || p.Digest != reviewed {
			return ErrStale
		}
		// Exceptions saved while inactive (admin=false) bite on activation:
		// never switch on a policy that leaves nobody able to administer.
		if err := ensureOtherAdmin(ctx, tx, 0); err != nil {
			return err
		}
		op, ref = "permissions.activate", reviewed
	}
	if _, err := tx.ExecContext(ctx, `UPDATE access_policy SET active = $1, version = version + 1,
		digest = $2, activated_at = CASE WHEN $1 THEN now() ELSE activated_at END,
		activated_by = CASE WHEN $1 THEN $3::bigint ELSE activated_by END WHERE id = 1`, on, ref, actor); err != nil {
		return err
	}
	if err := writeAudit(ctx, tx, Audit{Actor: actor, Operation: op, Ref: ref, Result: "ok"}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.Invalidate()
	return nil
}

// AuditEntry is the read model of access_audit.
type AuditEntry struct {
	ID        int64     `json:"id"`
	At        time.Time `json:"at"`
	ActorID   int       `json:"actorId"`
	SubjectID int       `json:"subjectId"`
	Operation string    `json:"operation"`
	Ref       string    `json:"ref"`
	Result    string    `json:"result"`
	Reason    string    `json:"reason"`
}

// AuditList pages the trail newest first; before=0 starts at the top.
func (s *Service) AuditList(ctx context.Context, before int64, limit int) ([]AuditEntry, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, at::text, COALESCE(actor_id, 0), COALESCE(subject_id, 0), operation, ref, result, reason
		FROM access_audit WHERE ($1 = 0 OR id < $1) ORDER BY id DESC LIMIT $2`, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		var at string
		if err := rows.Scan(&e.ID, &at, &e.ActorID, &e.SubjectID, &e.Operation, &e.Ref, &e.Result, &e.Reason); err != nil {
			return nil, err
		}
		e.At = dbutil.ParseTime(at)
		out = append(out, e)
	}
	return out, rows.Err()
}
