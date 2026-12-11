package publicationintent

import (
	"context"

	"github.com/lgldsilva/jackui/internal/nodelease"
)

// Candidate is an intent a node's worker may try to claim: the intent and
// the principal Execute must be invoked for (the owner, re-authorized by the
// Executor's Authorizer on every operation — never trusted as-is).
type Candidate struct {
	IntentID string
	OwnerID  int64
	// AccountID is the Drive account the intent uploads to (a throttle
	// pauses one account's uploads, not the node's).
	AccountID string
}

const (
	// MaxCandidates bounds one ClaimableForNode listing.
	MaxCandidates = 100
	// MaxExcluded bounds the ids one listing may skip.
	MaxExcluded = 1000
	// MaxExcludedAccounts bounds the accounts one listing may skip.
	MaxExcludedAccounts = 100
)

// ClaimableForNode lists, oldest first, up to limit intents whose source is
// nodeID, in a state a Claim accepts, with no live lease, other than the
// excluded ids (a worker's backoff: the limit then reaches past them). It is a hint, not
// a claim: Claim decides, under its own conditions, and may still refuse
// (ErrLeaseUnavailable) a candidate another worker took in between.
func (s *Store) ClaimableForNode(ctx context.Context, nodeID string, limit int, exclude []string) ([]Candidate, error) {
	return s.ClaimableForNodeExcept(ctx, nodeID, limit, exclude, nil)
}

// ClaimableForNodeExcept is ClaimableForNode that also skips every intent
// uploading to one of the excluded accounts (paused by a Drive throttle), so
// the other accounts' intents are listed past them.
func (s *Store) ClaimableForNodeExcept(ctx context.Context, nodeID string, limit int, exclude, accounts []string) ([]Candidate, error) {
	if exclude == nil {
		exclude = []string{}
	}
	if accounts == nil {
		accounts = []string{}
	}
	if !s.valid() || ctx == nil || !nodelease.ValidNodeID(nodeID) || limit <= 0 || limit > MaxCandidates ||
		len(exclude) > MaxExcluded || len(accounts) > MaxExcludedAccounts {
		return nil, ErrInvalid
	}
	// The same state and lease conditions as Claim's UPDATE.
	rows, err := s.db.QueryContext(ctx, `SELECT id, owner_id, target_account_id FROM publication_intents
	 WHERE source_node_id = $1 AND (target_node_id IS NULL OR target_node_id = $1) AND state IN ('staged','publishing','remote_created')
	 AND (lease_expires_at IS NULL OR lease_expires_at <= clock_timestamp())
	 AND NOT (id = ANY($3::text[])) AND NOT (target_account_id = ANY($4::text[]))
	 ORDER BY created_at, id LIMIT $2`, nodeID, limit, exclude, accounts)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Candidate
	for rows.Next() {
		var c Candidate
		if err := rows.Scan(&c.IntentID, &c.OwnerID, &c.AccountID); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
