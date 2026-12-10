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
}

const (
	// MaxCandidates bounds one ClaimableForNode listing.
	MaxCandidates = 100
	// MaxExcluded bounds the ids one listing may skip.
	MaxExcluded = 1000
)

// ClaimableForNode lists, oldest first, up to limit intents whose source is
// nodeID, in a state a Claim accepts, with no live lease, other than the
// excluded ids (a worker's backoff: the limit then reaches past them). It is a hint, not
// a claim: Claim decides, under its own conditions, and may still refuse
// (ErrLeaseUnavailable) a candidate another worker took in between.
func (s *Store) ClaimableForNode(ctx context.Context, nodeID string, limit int, exclude []string) ([]Candidate, error) {
	if exclude == nil {
		exclude = []string{}
	}
	if !s.valid() || ctx == nil || !nodelease.ValidNodeID(nodeID) || limit <= 0 || limit > MaxCandidates || len(exclude) > MaxExcluded {
		return nil, ErrInvalid
	}
	// The same state and lease conditions as Claim's UPDATE.
	rows, err := s.db.QueryContext(ctx, `SELECT id, owner_id FROM publication_intents
	 WHERE source_node_id = $1 AND (target_node_id IS NULL OR target_node_id = $1) AND state IN ('staged','publishing','remote_created')
	 AND (lease_expires_at IS NULL OR lease_expires_at <= clock_timestamp())
	 AND NOT (id = ANY($3::text[]))
	 ORDER BY created_at, id LIMIT $2`, nodeID, limit, exclude)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Candidate
	for rows.Next() {
		var c Candidate
		if err := rows.Scan(&c.IntentID, &c.OwnerID); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
