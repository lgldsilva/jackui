package publicationintent

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/lgldsilva/jackui/internal/seedgoal"
)

type packOrder struct {
	Owner int64
	PackKey
	Generation int64
}

type orderContextKey struct{}

const orderVersion = `SELECT generation,requested FROM publication_pack_seed_orders
 WHERE owner_id=$1 AND info_hash=$2 AND account_id=$3 AND logical_id=$4`

// BeginSeedBatch captures the last order before admission. Keep this snapshot
// across chunks, including the single-row fallback after a conflict.
func (s *Store) BeginSeedBatch(ctx context.Context, owner int64, k PackKey) (*BatchSeedOrder, error) {
	order := packOrder{Owner: owner, PackKey: k}
	var requested bool
	err := s.db.QueryRowContext(ctx, orderVersion, owner, k.InfoHash, k.AccountID, k.LogicalID).Scan(&order.Generation, &requested)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return &BatchSeedOrder{order: order}, nil
}

func (o packOrder) lock(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(jsonb_build_array('pack-seed',$1::bigint,$2::text,$3::text,$4::text)::text,0))`, o.Owner, o.InfoHash, o.AccountID, o.LogicalID)
	return err
}

// Use one parameterized statement for package commands and batch inheritance.
// A NULL id list targets the entire pack, an empty list targets no rows.
const changePackSeed = `UPDATE publication_intents i SET seed_requested=$5,seed_error=''
 WHERE i.owner_id = $1 AND i.asset_version = $2 AND i.target_account_id = $3 AND i.destination_id = $4
 AND i.source_path LIKE 'swarm/%' AND i.remote_dir <> ''
 AND ($6::text[] IS NULL OR i.id=ANY($6::text[]))
 AND i.seed_requested<>$5 AND (NOT $5 OR (
 i.state <> 'failed' AND NOT EXISTS
 (SELECT 1 FROM publication_intent_archives a WHERE a.intent_id=i.id)
 AND EXISTS (SELECT 1 FROM publication_drive_destinations d
 WHERE d.account_id=$3 AND d.logical_id=$4 AND d.enabled AND d.seed_path<>'')
 AND EXISTS (SELECT 1 FROM publication_drive_grants g JOIN users u ON u.id=g.user_id
 WHERE g.user_id=$1 AND g.account_id=$3 AND g.logical_id=$4 AND u.status='active' AND u.role IN ('user','admin'))))`

func (s SeedRequests) SetPackSeed(ctx context.Context, owner int64, k PackKey, start bool) (int64, error) {
	if s.Store == nil || ctx == nil || owner <= 0 || !k.valid() {
		return 0, ErrInvalid
	}
	k.InfoHash = strings.ToLower(k.InfoHash)
	if start {
		if s.Authorizer == nil {
			return 0, ErrSeedNotGranted
		}
		err := s.Authorizer.Authorize(ctx, Authorization{PrincipalID: owner, DestinationID: k.LogicalID, AccountID: k.AccountID})
		if errors.Is(err, ErrAuthorizationRefused) {
			return 0, ErrSeedNotGranted
		}
		if err != nil {
			return 0, err
		}
	}
	tx, err := s.Store.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	o := packOrder{Owner: owner, PackKey: k}
	if err = o.lock(ctx, tx); err != nil {
		return 0, err
	}
	return o.change(ctx, tx, start)
}

func (o packOrder) change(ctx context.Context, tx *sql.Tx, start bool) (int64, error) {
	args := []any{o.Owner, o.InfoHash, o.AccountID, o.LogicalID}
	var exists, seedable, granted bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM publication_intents i WHERE i.owner_id = $1 AND i.asset_version = $2 AND i.target_account_id = $3 AND i.destination_id = $4
 AND i.source_path LIKE 'swarm/%' AND i.remote_dir <> ''),
 EXISTS (SELECT 1 FROM publication_drive_destinations d
 WHERE d.account_id=$3 AND d.logical_id=$4 AND d.enabled AND d.seed_path<>''),
 EXISTS (SELECT 1 FROM publication_drive_grants g JOIN users u ON u.id=g.user_id
 WHERE g.user_id=$1 AND g.account_id=$3 AND g.logical_id=$4 AND u.status='active' AND u.role IN ('user','admin'))`, args...).Scan(&exists, &seedable, &granted)
	if err != nil {
		return 0, err
	}
	if !exists {
		return 0, ErrNotFound
	}
	if start && !granted {
		return 0, ErrSeedNotGranted
	}
	if start && !seedable {
		return 0, ErrNotSeedable
	}
	args = append(args, start)
	_, err = tx.ExecContext(ctx, `INSERT INTO publication_pack_seed_orders AS o
 (owner_id,info_hash,account_id,logical_id,generation,requested) VALUES($1,$2,$3,$4,1,$5)
 ON CONFLICT(owner_id,info_hash,account_id,logical_id)
 DO UPDATE SET generation=o.generation+1,requested=EXCLUDED.requested`, args...)
	if err != nil {
		return 0, err
	}
	result, err := tx.ExecContext(ctx, changePackSeed, append(args, nil)...)
	if err != nil {
		return 0, NodeFenced(err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := seedgoal.Drive(ctx, tx, seedgoal.Key{Owner: o.Owner, Hash: o.InfoHash}, nil); err != nil {
		return 0, err
	}
	return n, tx.Commit()
}

// BatchSeedOrder is the pack order visible at admission, before a background
// run may be queued. The job has its own cancellation context.
type BatchSeedOrder struct {
	order packOrder
}

func (b *BatchSeedOrder) Context(ctx context.Context) context.Context {
	if b == nil {
		return ctx
	}
	return context.WithValue(ctx, orderContextKey{}, b)
}

// Apply an intervening pack order only to rows created or restaged here.
// Existing rows may already carry a later single-file decision.
func inheritOrder(ctx context.Context, tx *sql.Tx, ids []string) error {
	b, _ := ctx.Value(orderContextKey{}).(*BatchSeedOrder)
	if b == nil || len(ids) == 0 {
		return nil
	}
	o := b.order
	if err := o.lock(ctx, tx); err != nil {
		return err
	}
	args := []any{o.Owner, o.InfoHash, o.AccountID, o.LogicalID}
	var generation int64
	var requested bool
	err := tx.QueryRowContext(ctx, orderVersion, args...).Scan(&generation, &requested)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil || generation <= o.Generation {
		return err
	}
	_, err = tx.ExecContext(ctx, changePackSeed, append(args, requested, ids)...)
	return err
}

// RequestBatchSeed handles the original seed=true default. Serialize it
// with pack commands so an old callback cannot undo a stop.
func (s SeedRequests) RequestBatchSeed(ctx context.Context, b *BatchSeedOrder, id string) error {
	o := b.order
	if s.Authorizer == nil || s.Store == nil {
		return ErrInvalid
	}
	if err := s.Authorizer.Authorize(ctx, Authorization{PrincipalID: o.Owner, DestinationID: o.LogicalID, AccountID: o.AccountID}); err != nil {
		return err
	}
	tx, err := s.Store.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = o.lock(ctx, tx); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE publication_intents i SET seed_requested=true,seed_error=''
 WHERE i.owner_id = $1 AND i.asset_version = $2 AND i.target_account_id = $3 AND i.destination_id = $4
 AND i.source_path LIKE 'swarm/%' AND i.remote_dir <> '' AND i.id=$5 AND NOT i.seed_requested AND i.state <> 'failed' AND NOT EXISTS
 (SELECT 1 FROM publication_intent_archives a WHERE a.intent_id=i.id) AND EXISTS (SELECT 1 FROM publication_drive_destinations d
 WHERE d.account_id=$3 AND d.logical_id=$4 AND d.enabled AND d.seed_path<>'') AND EXISTS (SELECT 1 FROM publication_drive_grants g JOIN users u ON u.id=g.user_id
 WHERE g.user_id=$1 AND g.account_id=$3 AND g.logical_id=$4 AND u.status='active' AND u.role IN ('user','admin'))
 AND NOT EXISTS(SELECT 1 FROM publication_pack_seed_orders WHERE owner_id=$1 AND info_hash=$2
 AND account_id=$3 AND logical_id=$4 AND generation>$6)`, o.Owner, o.InfoHash, o.AccountID, o.LogicalID, id, o.Generation)
	if err != nil {
		return NodeFenced(err)
	}
	return tx.Commit()
}
