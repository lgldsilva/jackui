package publicationseed

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/push"
	"github.com/lgldsilva/jackui/internal/seedgoal"
)

// qStalled: torrents asked to seed with a recorded reason for not seeding. A
// torrent seeds whole or not at all, and a failed activation is recorded on
// one of its links only, so ONE reason stops the torrent whatever its other
// links say. Left out: a file still uploading, an archived file (the owner
// parked the pack), and a torrent the owner seeds another way (from another
// destination, or from completed downloads covering the same files). Two destinations share the torrent's downloads rows and its one
// activation: a link whose row carries a reason elsewhere proves nothing. $1 is the
// reason recorded on an empty file, which is not a stall. The pack's name is
// the folder carrying its own " [<hash8>]", like in publicationintent's qPacks.
const qStalled = `WITH own AS (
	  SELECT DISTINCT user_id, lower(info_hash) AS hash, file_index::text AS idx FROM downloads
	  WHERE status = 'completed' AND NOT keep_seeding AND archived_at IS NULL AND seed_stopped_at IS NULL),
	 s AS (
	  SELECT i.*, split_part(i.source_path, '/', 2) AS hash, split_part(i.source_path, '/', 3) AS idx
	  FROM publication_intents i WHERE i.source_path LIKE 'swarm/%'),
	 f AS (
	  SELECT s.*, own.idx IS NOT NULL AS owned,
	   a.intent_id IS NOT NULL AS archived,
	   CASE WHEN s.state = 'remote_verified' AND s.seed_requested AND s.seed_error NOT IN ('', $1) THEN s.seed_error END AS reason
	  FROM s LEFT JOIN publication_intent_archives a ON a.intent_id = s.id
	   LEFT JOIN own ON own.user_id = s.owner_id AND own.hash = s.hash AND own.idx = s.idx),
	 bad AS (SELECT DISTINCT seed_download_id AS id FROM f WHERE reason IS NOT NULL AND seed_download_id IS NOT NULL),
	 g AS (
	  SELECT owner_id, hash, target_account_id AS account, destination_id AS destination,
	   COALESCE(substring(min(remote_dir) from '(?:^|/)([^/]* \[' || left(hash, 8) || '\])(?:/|$)'), min(display_name), '') AS name,
	   mode() WITHIN GROUP (ORDER BY reason) FILTER (WHERE reason IS NOT NULL) AS reason,
	   count(*) FILTER (WHERE seed_requested AND seed_download_id IS NOT NULL) AS linked,
	   bool_or(bad.id IS NOT NULL) AS shares_bad,
	   count(*) FILTER (WHERE state IN ('staged', 'publishing', 'remote_created')) AS uploading,
	   count(*) FILTER (WHERE archived) AS archived,
	   bool_and(owned) FILTER (WHERE seed_error <> $1) AS owned
	  FROM f LEFT JOIN bad ON bad.id = f.seed_download_id GROUP BY 1, 2, 3, 4)
	 SELECT g.owner_id, g.hash, g.account, g.destination, g.name, g.reason,
	  COALESCE((SELECT string_agg(tr.domain, ',' ORDER BY tr.domain) FROM publication_tracker_domains tr
	    WHERE tr.owner_id = g.owner_id AND tr.info_hash = g.hash), '')
	 FROM g
	 WHERE NOT EXISTS (SELECT 1 FROM seed_goals goal WHERE goal.user_id=g.owner_id AND goal.info_hash=g.hash AND goal.eligible>0 AND goal.met_at IS NULL)
 AND g.reason IS NOT NULL AND g.uploading = 0 AND g.archived = 0
	  AND NOT EXISTS (SELECT 1 FROM g o WHERE o.owner_id = g.owner_id AND o.hash = g.hash
	    AND o.linked > 0 AND NOT o.shares_bad AND o.reason IS NULL AND o.archived = 0)
	  AND NOT g.owned AND NOT EXISTS (SELECT 1 FROM own WHERE own.user_id = g.owner_id AND own.hash = g.hash AND own.idx = $2::text)
	 ORDER BY 1, 2, 3, 4`

// Stalled lists the torrents asked to seed from Drive that seed nothing.
func (s *PGIntents) Stalled(ctx context.Context) ([]Stalled, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	// The planner cannot size the CTEs. Right after a big pack is linked, its
	// guess of one row makes a nested loop of tens of thousands squared.
	if _, err := tx.ExecContext(ctx, `SET LOCAL enable_nestloop = off`); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, qStalled, publicationintent.SeedErrorEmptyFile, strconv.Itoa(downloads.FileIndexWholeTorrent))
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

// CommitStall serializes the last ownership check with feed insertion.
func (s *PGIntents) CommitStall(ctx context.Context, due []Stalled, hours int) ([]Stalled, error) {
	if len(due) == 0 {
		return nil, nil
	}
	owner := due[0].OwnerID
	hashes := make([]string, 0, len(due))
	for _, d := range due {
		hashes = append(hashes, d.InfoHash)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := seedgoal.Lock(ctx, tx, hashes); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT info_hash FROM seed_goals WHERE user_id=$1 AND info_hash=ANY($2)
 AND eligible>0 AND met_at IS NULL ORDER BY info_hash FOR UPDATE`, owner, hashes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	owned := map[string]bool{}
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		owned[h] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	send := slices.DeleteFunc(slices.Clone(due), func(d Stalled) bool { return d.OwnerID != owner || owned[d.InfoHash] })
	if len(send) == 0 {
		return nil, nil
	}
	title, body := alertFor(send, hours)
	if err := push.AddNotificationTx(ctx, tx, int(owner), title, body); err != nil {
		return nil, err
	}
	return send, tx.Commit()
}
