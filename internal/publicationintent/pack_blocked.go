package publicationintent

import "context"

// qPackBlocked is why packs do not seed, from the files left out of $2; $3 is the
// reason that stops nothing. One that may name a path is not told.
const qPackBlocked = `SELECT i.asset_version, i.target_account_id, i.destination_id,
 COALESCE(mode() WITHIN GROUP (ORDER BY i.seed_error) FILTER (WHERE strpos(i.seed_error, '/') = 0), '')
 FROM publication_intents i
 WHERE i.owner_id = $1 AND i.source_path LIKE 'swarm/%' AND i.remote_dir <> ''
  AND i.seed_requested AND i.seed_error NOT IN ('', $3)
  AND i.id NOT IN (SELECT unnest($2::text[]))
  AND NOT EXISTS (SELECT 1 FROM publication_intent_archives a WHERE a.intent_id = i.id)
 GROUP BY 1, 2, 3`

// addBlocked marks the packs of a partial listing whose only seed error is on a
// file left out of it. A pack seeds whole or not at all and its reason may be
// recorded on one file, so it stops the files shown too. It counts as one error,
// whatever the number of files left out.
func (s *Store) addBlocked(ctx context.Context, owner int64, packs []PackSummary, only []string) error {
	quiet := map[PackKey]*PackSummary{}
	for i := range packs {
		if p := &packs[i]; p.SeedRequested > 0 && p.SeedErrors == 0 {
			quiet[p.PackKey] = p
		}
	}
	if only == nil || len(quiet) == 0 {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, qPackBlocked, owner, only, SeedErrorEmptyFile)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key PackKey
		var reason string
		if err := rows.Scan(&key.InfoHash, &key.AccountID, &key.LogicalID, &reason); err != nil {
			return err
		}
		if p := quiet[key]; p != nil {
			p.SeedErrors, p.SeedReason = 1, reason
		}
	}
	return rows.Err()
}
