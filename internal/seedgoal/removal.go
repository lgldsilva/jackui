package seedgoal

import (
	"context"
	"database/sql"
)

// Under the hash lock, an unscoped local removal cannot affect a goal
// without an existing ledger, a sibling download or owner-supplied Drive
// domains. File purge still checks publication references independently.
func needsGoalLoad(ctx context.Context, tx *sql.Tx, changes []Source) (bool, error) {
	if len(changes) != 1 || !changes[0].Gone || changes[0].Scoped || changes[0].Drive {
		return true, nil
	}
	k := changes[0].Key
	var needed bool
	err := tx.QueryRowContext(ctx, `SELECT
 EXISTS (SELECT 1 FROM seed_goals WHERE user_id=$1 AND info_hash=$2) OR
 EXISTS (SELECT 1 FROM downloads WHERE user_id=$1 AND lower(info_hash)=$2 AND NOT keep_seeding) OR
 EXISTS (SELECT 1 FROM publication_tracker_domains WHERE owner_id=$1 AND info_hash=$2)`, k.Owner, k.Hash).Scan(&needed)
	return needed, err
}
