package publicationintent

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// A PACK is every direct (swarm) intent of one owner publishing files of one
// multi-file torrent to one destination: the files that go into the
// torrent's Drive folder (remote_dir <> ''). A pack of thousands of files is
// listed, cancelled and resumed as one unit, so the Downloads page never
// needs one row per file to show or control it.

// PackKey names one pack of an owner.
type PackKey struct {
	InfoHash  string // the torrent (asset_version of its intents)
	AccountID string
	LogicalID string
}

func (k PackKey) valid() bool {
	return len(k.InfoHash) == 40 && strings.Trim(strings.ToLower(k.InfoHash), "0123456789abcdef") == "" &&
		k.AccountID != "" && k.LogicalID != ""
}

// SeedErrorEmptyFile is the seed_error of a file with no content: the seed
// goes on without it, so it is not a problem of its pack.
const SeedErrorEmptyFile = "an empty file has nothing to seed"

// PackSummary aggregates a pack's intents by state.
type PackSummary struct {
	PackKey
	// Folder is the pack's top Drive folder ("<torrent name> [<hash8>]").
	Folder string
	Total  int
	// Running holds a live lease now; Waiting is staged, publishing or
	// remote_created without one (queued, or backing off after an error).
	Running, Waiting, Verified, Cancelled, Failed, Archived int
	TotalBytes, VerifiedBytes                               int64
	SeedRequested, Seeding, SeedErrors, SeedPending         int
	// SeedReason is the most common reason among SeedErrors ("" none).
	SeedReason string
	// Nodes run the pack's intents; RunningIDs are the intents leased now
	// (their live progress is per node).
	Nodes      []string
	RunningIDs []string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

const (
	// MaxPacks bounds one Packs listing.
	MaxPacks = 200
	// MaxPackPage bounds one PackPage listing.
	MaxPackPage = 200
)

// packMember is the predicate of a pack's intents (owner $1, hash $2,
// account $3, logical $4).
const packMember = `i.owner_id = $1 AND i.asset_version = $2 AND i.target_account_id = $3 AND i.destination_id = $4
 AND i.source_path LIKE 'swarm/%' AND i.remote_dir <> ''`

const (
	// The pack's name is the folder carrying its own " [<hash8>]" (a watch
	// folder may put the pack under sub-folders); a single-file torrent
	// under a sub-folder has no such folder and is named after its file.
	leaseLive = `(i.state IN ('staged','publishing','remote_created') AND i.lease_expires_at > clock_timestamp())`
	qPacks    = `SELECT i.asset_version, i.target_account_id, i.destination_id, COALESCE(substring(min(i.remote_dir) from '(?:^|/)([^/]* \[' || left(i.asset_version, 8) || '\])(?:/|$)'), min(i.display_name)),
	 count(*),
	 count(*) FILTER (WHERE ` + leaseLive + `),
	 count(*) FILTER (WHERE i.state IN ('staged','publishing','remote_created') AND NOT COALESCE(` + leaseLive + `, false)),
	 count(*) FILTER (WHERE i.state = 'remote_verified'),
	 count(*) FILTER (WHERE i.state = 'failed' AND i.failure = 'cancelled'),
	 count(*) FILTER (WHERE i.state = 'failed' AND i.failure IS DISTINCT FROM 'cancelled'),
	 count(a.intent_id),
	 COALESCE(sum(i.content_size), 0),
	 COALESCE(sum(i.content_size) FILTER (WHERE i.state = 'remote_verified'), 0),
	 count(*) FILTER (WHERE i.seed_requested),
	 count(*) FILTER (WHERE i.seed_download_id IS NOT NULL AND a.intent_id IS NULL),
	 count(*) FILTER (WHERE i.seed_requested AND i.seed_error NOT IN ('', '` + SeedErrorEmptyFile + `') AND a.intent_id IS NULL),
	 COALESCE(mode() WITHIN GROUP (ORDER BY i.seed_error) FILTER (WHERE i.seed_requested AND i.seed_error NOT IN ('', '` + SeedErrorEmptyFile + `') AND a.intent_id IS NULL), ''),
 count(*) FILTER (WHERE i.seed_requested<>(i.seed_download_id IS NOT NULL) AND i.seed_error='' AND i.state<>'failed' AND a.intent_id IS NULL),
 string_agg(DISTINCT i.source_node_id, ','),
	 COALESCE(string_agg(i.id, ',') FILTER (WHERE ` + leaseLive + `), ''),
	 min(i.created_at), max(i.updated_at)
	 FROM publication_intents i LEFT JOIN publication_intent_archives a ON a.intent_id = i.id
	 WHERE i.owner_id = $1 AND i.source_path LIKE 'swarm/%' AND i.remote_dir <> ''
	  AND NOT EXISTS (SELECT 1 FROM unnest($3::text[]) w(id) WHERE w.id = i.id)
	 GROUP BY 1, 2, 3 ORDER BY max(i.updated_at) DESC, 1, 2, 3 LIMIT $2`
	// qPackPage orders a pack's files by what needs attention: the ones
	// running, then refused, then queued, then cancelled, then published.
	qPackPage = `SELECT ` + intentColumns + `, ` + archivedAtOfIntent + ` FROM publication_intents
	 WHERE id IN (SELECT i.id FROM publication_intents i WHERE ` + packMember + ` AND (` + packFilters + `)
	  AND NOT EXISTS (SELECT 1 FROM unnest($8::text[]) w(id) WHERE w.id = i.id))
	 ORDER BY CASE
	  WHEN state IN ('staged','publishing','remote_created') AND lease_expires_at > clock_timestamp() THEN 0
	  WHEN state = 'failed' AND failure IS DISTINCT FROM 'cancelled' THEN 1
	  WHEN state IN ('staged','publishing','remote_created') THEN 2
	  WHEN state = 'failed' THEN 3
	  ELSE 4 END, remote_dir, display_name, id
	 OFFSET $6 LIMIT $7`
	packFilters = `$5 = 'all'
	 OR ($5 = 'active' AND i.state IN ('staged','publishing','remote_created'))
	 OR ($5 = 'failed' AND i.state = 'failed')
	 OR ($5 = 'done' AND i.state = 'remote_verified')`
	qPackMembers = `SELECT i.id, i.owner_id, i.source_path, i.source_node_id, i.state, i.seed_requested,i.remote_dir FROM publication_intents i WHERE ` + packMember
	qCancelPack  = `UPDATE publication_intents i SET state='failed', failure=$5,
	 lease_owner=NULL, lease_expires_at=NULL, lease_node_instance=NULL, lease_node_epoch=NULL,
	 revision=revision+1, updated_at=clock_timestamp()
	 WHERE ` + packMember + ` AND i.state IN ('staged','publishing')`
	// qRestagePack is qRestageIntent for every cancelled file of the pack
	// (each stays on the node it was on).
	qRestagePack = `UPDATE publication_intents i SET state='staged', failure=NULL,
	 lease_owner=NULL, lease_expires_at=NULL, lease_node_instance=NULL, lease_node_epoch=NULL,
	 revision=revision+1, updated_at=clock_timestamp()
	 WHERE ` + packMember + ` AND i.state='failed' AND i.failure=$5 AND i.remote_object_id IS NULL`
	// qIntentsByOwnerStandalone is qIntentsByOwner without pack members.
	qIntentsByOwnerStandalone = `SELECT ` + intentColumns + `, ` + archivedAtOfIntent + ` FROM publication_intents
	 WHERE id IN (SELECT p.id FROM publication_intents p WHERE p.owner_id = $1
	  AND NOT (p.source_path LIKE 'swarm/%' AND p.remote_dir <> '')
	  AND NOT EXISTS (SELECT 1 FROM unnest($3::text[]) w(id) WHERE w.id = p.id)
	  ORDER BY (p.state IN ('staged','publishing','remote_created')) DESC, p.created_at DESC, p.id DESC LIMIT $2)
	 ORDER BY created_at DESC, id DESC`
)

// PackFilter selects a pack page's files.
type PackFilter string

const (
	PackAll    PackFilter = "all"
	PackActive PackFilter = "active"
	PackFailed PackFilter = "failed"
	PackDone   PackFilter = "done"
)

// ValidPackFilter reports whether f is one of the filters.
func ValidPackFilter(f PackFilter) bool {
	return f == PackAll || f == PackActive || f == PackFailed || f == PackDone
}

// Packs lists an owner's packs, most recently changed first. The intents named
// in without are left out of every count and sum, and a pack left with no file is
// not listed.
func (s *Store) Packs(ctx context.Context, owner int64, limit int, without ...string) ([]PackSummary, error) {
	if !s.valid() || ctx == nil || owner <= 0 || limit <= 0 || limit > MaxPacks {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, qPacks, owner, limit, idList(without)) // NOSONAR: go:S2077 — compile-time constant query, every value is a bind parameter
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PackSummary{}
	for rows.Next() {
		p, err := scanPack(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func scanPack(rows *sql.Rows) (PackSummary, error) {
	var p PackSummary
	var nodes, running string
	if err := rows.Scan(&p.InfoHash, &p.AccountID, &p.LogicalID, &p.Folder, &p.Total, &p.Running, &p.Waiting, &p.Verified,
		&p.Cancelled, &p.Failed, &p.Archived, &p.TotalBytes, &p.VerifiedBytes, &p.SeedRequested, &p.Seeding, &p.SeedErrors, &p.SeedReason, &p.SeedPending,
		&nodes, &running, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return PackSummary{}, err
	}
	p.Nodes = splitList(nodes)
	p.RunningIDs = splitList(running)
	return p, nil
}

func splitList(s string) []string {
	if s == "" {
		return []string{}
	}
	return strings.Split(s, ",")
}

// PackPage lists one page of a pack's files (see qPackPage for the order),
// skipping the intents named in without.
func (s *Store) PackPage(ctx context.Context, owner int64, k PackKey, f PackFilter, offset, limit int, without ...string) ([]Intent, error) {
	if !s.valid() || ctx == nil || owner <= 0 || !k.valid() || !ValidPackFilter(f) || offset < 0 || limit <= 0 || limit > MaxPackPage {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, qPackPage, owner, strings.ToLower(k.InfoHash), k.AccountID, k.LogicalID, string(f), offset, limit, idList(without)) // NOSONAR: go:S2077 — compile-time constant query, every value is a bind parameter
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Intent{}
	for rows.Next() {
		in, err := scanArchivedIntent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

// PackMembers lists every intent of a pack, LIGHT: only ID, OwnerID,
// SourcePath, SourceNodeID, State, RemoteDir and SeedRequested are set — what a batch
// request reads once to tell the files already asked for (a pack may hold
// tens of thousands of files).
func (s *Store) PackMembers(ctx context.Context, owner int64, k PackKey) ([]Intent, error) {
	if !s.valid() || ctx == nil || owner <= 0 || !k.valid() {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, qPackMembers, owner, strings.ToLower(k.InfoHash), k.AccountID, k.LogicalID) // NOSONAR: go:S2077 — compile-time constant query, every value is a bind parameter
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Intent{}
	for rows.Next() {
		var in Intent
		var state string
		if err := rows.Scan(&in.ID, &in.OwnerID, &in.SourcePath, &in.SourceNodeID, &state, &in.SeedRequested, &in.RemoteDir); err != nil {
			return nil, err
		}
		in.State = State(state)
		out = append(out, in)
	}
	return out, rows.Err()
}

// CancelPack cancels every file of the pack still staged or publishing
// (Cancel for each, in one statement); it returns how many it cancelled.
func (s *Store) CancelPack(ctx context.Context, owner int64, k PackKey) (int64, error) {
	return s.CancelPackSample(ctx, owner, k, nil)
}

// RestagePack stages again every cancelled file of the pack that recorded
// no remote object (Restage for each); it returns how many.
func (s *Store) RestagePack(ctx context.Context, owner int64, k PackKey) (int64, error) {
	return s.packUpdate(ctx, qRestagePack, owner, k)
}

func (s *Store) packUpdate(ctx context.Context, q string, owner int64, k PackKey) (int64, error) {
	if !s.valid() || ctx == nil || owner <= 0 || !k.valid() {
		return 0, ErrInvalid
	}
	res, err := s.db.ExecContext(ctx, q, owner, strings.ToLower(k.InfoHash), k.AccountID, k.LogicalID, CancelledFailure)
	if err != nil {
		return 0, NodeFenced(err)
	}
	return res.RowsAffected()
}

// ForOwnerStandalone is ForOwner without the intents that belong to a pack
// (listed by Packs instead), so a pack of thousands of files never crowds
// the owner's other publications out of the page.
func (s *Store) ForOwnerStandalone(ctx context.Context, owner int64, limit int, without ...string) ([]Intent, error) {
	if !s.valid() || ctx == nil || limit <= 0 || limit > MaxOwnerList {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, qIntentsByOwnerStandalone, owner, limit, idList(without)) // NOSONAR: go:S2077 — compile-time constant query, every value is a bind parameter
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Intent{}
	for rows.Next() {
		in, err := scanArchivedIntent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}
