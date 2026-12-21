package publicationintent

import "context"

// qIntentsByOwnerPaged pages one owner's non-archived intents in ascending id
// order (the file manager's drive source). One raw literal — no concatenation
// (go:S2077) — with the columns spelled out EXACTLY as intentColumns;
// owner_page_sql_test.go fails the build if the two ever drift. Every value
// is a bind parameter ($1 owner, $2 afterID, $3 limit).
const qIntentsByOwnerPaged = `SELECT id, idempotency_key, owner_id, source_node_id, source_path, asset_id, asset_version,
 destination_id, target_account_id, content_size, content_digest_algorithm, content_digest, evidence_mode, state, revision,
 remote_account_id, remote_object_id, remote_version, remote_checksum_algorithm, remote_checksum,
 verification_method, verification_algorithm, verification_digest, verified_at,
 observed_digest_algorithm, observed_digest, observed_drive_revision_id, observed_at,
 lease_owner, lease_expires_at, fencing_token, failure, created_at, updated_at, display_name,
 seed_requested, seed_download_id, seed_error, remote_dir, COALESCE(target_node_id, '')
 FROM publication_intents
 WHERE owner_id=$1 AND id > $2
   AND NOT EXISTS (SELECT 1 FROM publication_intent_archives a WHERE a.intent_id = publication_intents.id)
 ORDER BY id LIMIT $3`

// OwnerRowsAfter pages ONE owner's intents in bounded keyset reads: the
// non-archived rows with id > afterID in ascending id order, at most limit
// (<=0 refused, above MaxOwnerList clamped). ForOwner caps a single listing
// at MaxOwnerList (500) rows; the file manager walks an owner's whole
// publication set — tens of thousands of pack files — one bounded page at a
// time, advancing afterID with the last row's id and stopping on a short
// page. Archived intents never come back: the manager shows live files.
func (s *Store) OwnerRowsAfter(ctx context.Context, owner int64, afterID string, limit int) ([]Intent, error) {
	if !s.valid() || ctx == nil {
		return nil, ErrInvalid
	}
	if limit < 1 {
		return nil, nil
	}
	if limit > MaxOwnerList {
		limit = MaxOwnerList
	}
	rows, err := s.db.QueryContext(ctx, qIntentsByOwnerPaged, owner, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Intent{}
	for rows.Next() {
		in, err := scanIntent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}
