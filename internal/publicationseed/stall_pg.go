package publicationseed

import (
	"context"
	"strings"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// qStalled: torrents asked to seed whose every seedable file is stopped with a
// recorded reason. One healthy link, a file still uploading or an archived
// file (the owner parked the pack) leaves the torrent out. $1 is the reason
// recorded on an empty file, which is not a stall. The pack's name is the
// folder carrying its own " [<hash8>]", like in publicationintent's qPacks.
const qStalled = `SELECT g.owner_id, g.hash, g.account, g.destination, g.name, g.reason,
	 COALESCE((SELECT string_agg(tr.domain, ',' ORDER BY tr.domain) FROM publication_tracker_domains tr
	   WHERE tr.owner_id = g.owner_id AND tr.info_hash = g.hash), '')
	 FROM (
	  SELECT i.owner_id, split_part(i.source_path, '/', 2) AS hash, i.target_account_id AS account, i.destination_id AS destination,
	   COALESCE(substring(min(i.remote_dir) from '(?:^|/)([^/]* \[' || left(split_part(i.source_path, '/', 2), 8) || '\])(?:/|$)'), min(i.display_name), '') AS name,
	   mode() WITHIN GROUP (ORDER BY i.seed_error) FILTER (WHERE i.state = 'remote_verified' AND i.seed_requested AND i.seed_error NOT IN ('', $1)) AS reason,
	   count(*) FILTER (WHERE i.seed_requested AND i.seed_download_id IS NOT NULL AND i.seed_error = '') AS healthy,
	   count(*) FILTER (WHERE i.state IN ('staged', 'publishing', 'remote_created')) AS uploading,
	   count(a.intent_id) AS archived
	  FROM publication_intents i LEFT JOIN publication_intent_archives a ON a.intent_id = i.id
	  WHERE i.source_path LIKE 'swarm/%'
	  GROUP BY 1, 2, 3, 4) g
	 WHERE g.reason IS NOT NULL AND g.healthy = 0 AND g.uploading = 0 AND g.archived = 0
	 ORDER BY 1, 2, 3, 4`

// Stalled lists the torrents asked to seed from Drive that seed nothing.
func (s *PGIntents) Stalled(ctx context.Context) ([]Stalled, error) {
	rows, err := s.db.QueryContext(ctx, qStalled, publicationintent.SeedErrorEmptyFile)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Stalled
	for rows.Next() {
		var st Stalled
		var domains string
		if err := rows.Scan(&st.OwnerID, &st.InfoHash, &st.AccountID, &st.LogicalID, &st.Name, &st.Reason, &domains); err != nil {
			return nil, err
		}
		if domains != "" {
			st.Domains = strings.Split(domains, ",")
		}
		out = append(out, st)
	}
	return out, rows.Err()
}
