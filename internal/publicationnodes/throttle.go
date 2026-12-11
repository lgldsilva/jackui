package publicationnodes

import (
	"context"
	"time"

	"github.com/lgldsilva/jackui/internal/nodelease"
)

// A node pauses one Drive ACCOUNT's uploads while Drive throttles it (a rate
// limit or the account's daily upload quota) and keeps uploading for the
// other accounts. The pauses are shared here so every node can show them on
// the owner's pack cards.

// MaxThrottleReason bounds a recorded throttle reason.
const MaxThrottleReason = 64

// maxAccountID bounds an account id (the table's CHECK).
const maxAccountID = 320

// MaxThrottleAccounts bounds one Throttles lookup.
const MaxThrottleAccounts = 200

// Throttle is one account paused on one node until Until.
type Throttle struct {
	NodeID    string
	AccountID string
	Until     time.Time
	Reason    string
}

const (
	qSetThrottle = `INSERT INTO publication_node_throttles (node_id, account_id, throttled_until, reason)
	 VALUES ($1, $2, $3, $4)
	 ON CONFLICT (node_id, account_id) DO UPDATE SET throttled_until = EXCLUDED.throttled_until, reason = EXCLUDED.reason`
	qClearThrottle  = `DELETE FROM publication_node_throttles WHERE node_id = $1 AND account_id = $2`
	qClearThrottles = `DELETE FROM publication_node_throttles WHERE node_id = $1`
	qThrottles      = `SELECT node_id, account_id, throttled_until, reason FROM publication_node_throttles
	 WHERE account_id = ANY($1::text[]) AND throttled_until > clock_timestamp() ORDER BY throttled_until, node_id, account_id`
)

// SetThrottle records that nodeID pauses accountID's uploads until `until`
// for reason (a Drive reason code), or clears that pause (zero until). A
// reason that is not a plain code is recorded as "throttled".
func (s *Store) SetThrottle(ctx context.Context, nodeID, accountID string, until time.Time, reason string) error {
	if !s.valid() || ctx == nil || !nodelease.ValidNodeID(nodeID) || accountID == "" || len(accountID) > maxAccountID {
		return ErrInvalid
	}
	if until.IsZero() {
		_, err := s.db.ExecContext(ctx, qClearThrottle, nodeID, accountID)
		return err
	}
	if !plainReason(reason) {
		reason = "throttled"
	}
	_, err := s.db.ExecContext(ctx, qSetThrottle, nodeID, accountID, until, reason)
	return err
}

// ClearThrottles forgets every pause of nodeID: a worker starting afresh has
// none (its pauses live in memory).
func (s *Store) ClearThrottles(ctx context.Context, nodeID string) error {
	if !s.valid() || ctx == nil || !nodelease.ValidNodeID(nodeID) {
		return ErrInvalid
	}
	_, err := s.db.ExecContext(ctx, qClearThrottles, nodeID)
	return err
}

// Throttles lists the pauses still running for the given accounts, on any
// node, soonest end first. The caller passes only accounts it may show.
func (s *Store) Throttles(ctx context.Context, accounts []string) ([]Throttle, error) {
	if !s.valid() || ctx == nil || len(accounts) > MaxThrottleAccounts {
		return nil, ErrInvalid
	}
	out := []Throttle{}
	if len(accounts) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, qThrottles, accounts)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t Throttle
		if err := rows.Scan(&t.NodeID, &t.AccountID, &t.Until, &t.Reason); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func plainReason(r string) bool {
	if r == "" || len(r) > MaxThrottleReason {
		return false
	}
	for _, c := range r {
		if c != '_' && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return true
}
