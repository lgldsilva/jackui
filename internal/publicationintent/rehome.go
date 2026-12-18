package publicationintent

import (
	"context"
	"database/sql"
	"errors"

	"github.com/lgldsilva/jackui/internal/nodelease"
)

// Placement is where a direct (swarm) intent runs: Node claims it (its
// source node) and Target records the user's pick ("" = automatic; when set
// it equals Node, 0031).
type Placement struct {
	Node   string
	Target string
}

func (p Placement) valid() bool {
	return nodelease.ValidNodeID(p.Node) && (p.Target == "" || p.Target == p.Node)
}

// qRestageOn is qRestageIntent for a swarm intent, moved to the placement:
// 0031 lets source_node_id change only for a cancelled, unleased swarm
// intent with no remote object, which is exactly what this matches.
const qRestageOn = `UPDATE publication_intents SET state='staged', failure=NULL,
 source_node_id=$4, target_node_id=NULLIF($5,''),
 lease_owner=NULL, lease_expires_at=NULL, lease_node_instance=NULL, lease_node_epoch=NULL,
 revision=revision+1, updated_at=clock_timestamp()
 WHERE id=$1 AND owner_id=$2 AND state='failed' AND failure=$3 AND remote_object_id IS NULL
 AND lease_owner IS NULL AND source_path LIKE 'swarm/%' RETURNING ` + intentColumns

// RestageOn stages the owner's cancelled swarm intent again on the given
// placement, which may be another node than before (the user re-asked with
// another pick, e.g. because the first node is gone). ErrNotFound when the
// owner has no such intent, ErrConflict otherwise.
func (s *Store) RestageOn(ctx context.Context, owner int64, id string, at Placement) (Intent, error) {
	if !s.valid() || ctx == nil || owner <= 0 || id == "" || !at.valid() {
		return Intent{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return Intent{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if b, ok := ctx.Value(orderContextKey{}).(*BatchSeedOrder); ok {
		if err := b.order.lock(ctx, tx); err != nil {
			return Intent{}, err
		}
	}
	out, err := scanIntent(tx.QueryRowContext(ctx, qRestageOn, id, owner, CancelledFailure, at.Node, at.Target)) // NOSONAR: go:S2077 — compile-time constant query, every value is a bind parameter
	if err == nil {
		err = inheritOrder(ctx, tx, []string{id})
	}
	if err == nil {
		err = tx.Commit()
	} else {
		_ = tx.Rollback()
	}
	if !errors.Is(err, ErrNotFound) {
		return s.withArchive(ctx, out, NodeFenced(err))
	}
	return Intent{}, s.whyNotOwned(ctx, owner, id)
}
