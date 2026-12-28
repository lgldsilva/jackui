package seedgoal

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

const localSQL = `SELECT user_id,lower(info_hash),id,file_index,file_size,bytes_downloaded,started_at,completed_at,
 seed_stopped_at,status='completed',archived_at IS NOT NULL,status='paused',status='failed',linked,
 magnet,active_magnet,name,file_path FROM downloads WHERE NOT keep_seeding
 AND ($1::bigint=0 OR user_id=$1) AND ($2::text[] IS NULL OR lower(info_hash)=ANY($2))`
const driveSQL = `WITH domains AS (
 SELECT owner_id,info_hash FROM publication_tracker_domains
 WHERE (lower(domain)='amigos-share.club' OR lower(domain) LIKE '%.amigos-share.club') GROUP BY 1,2),
 files AS (SELECT i.*,split_part(source_path,'/',2) AS hash,split_part(source_path,'/',3) AS idx
 FROM publication_intents i JOIN users u ON u.id=i.owner_id
 WHERE source_path LIKE 'swarm/%' AND split_part(source_path,'/',4)='' AND content_size>0
 AND ($1::bigint=0 OR owner_id=$1) AND ($2::text[] IS NULL OR split_part(source_path,'/',2)=ANY($2)))
 SELECT f.owner_id,f.hash,f.idx,f.content_size,f.created_at,f.verified_at,f.state='remote_verified',
 a.intent_id IS NOT NULL,f.state='failed',f.seed_requested,
 d.id IS NOT NULL AND NOT bool_or(f.seed_error<>'') OVER (PARTITION BY f.seed_download_id),
 f.seed_error<>'',tr.owner_id IS NOT NULL,f.id,coalesce(f.display_name,'')
 FROM files f LEFT JOIN domains tr ON tr.owner_id=f.owner_id AND tr.info_hash=f.hash
 LEFT JOIN publication_intent_archives a ON a.intent_id=f.id
 LEFT JOIN downloads d ON d.id=f.seed_download_id AND d.user_id=f.owner_id AND lower(d.info_hash)=f.hash
 AND d.file_index::text=f.idx AND d.status='completed' AND d.archived_at IS NULL AND d.seed_stopped_at IS NULL`
const ledgerSQL = `SELECT user_id,info_hash,ARRAY(SELECT i.file_index FROM seed_goal_indices i
 WHERE i.user_id=g.user_id AND i.info_hash=g.info_hash ORDER BY i.file_index),pending,array_to_json(initial_complete),array_to_json(initial_incomplete),whole_earned,last_valid_at,continuity,progress,generation,coalesce(torrent_bytes,0),
 coalesce(selected_bytes,0),seeded_seconds,uploaded_bytes,history_unknown,eligible,warned,met_at,
 credited_until,progress_at,stopped_since,removed_at,reason FROM seed_goals g
 WHERE ($1::bigint=0 OR user_id=$1) AND ($2::text[] IS NULL OR info_hash=ANY($2)) ORDER BY user_id,info_hash`

type batch struct {
	owner   int64
	hashes  []string
	sources map[Key][]Source
	goals   map[Key]*goal
	read    func(string) (int64, bool)
}

var validHash = regexp.MustCompile("^[a-f0-9]{40}$")

func (b *batch) add(r Source) {
	if validHash.MatchString(r.Hash) && r.Index >= -2 && r.Index <= 2147483647 {
		b.sources[r.Key] = append(b.sources[r.Key], r)
	}
}

func (b *batch) local(rows *sql.Rows) error {
	var r Source
	var magnet, active string
	err := rows.Scan(&r.Owner, &r.Hash, &r.DownloadID, &r.Index, &r.Size, &r.Bytes, &r.Started, &r.Completed, &r.Stop, &r.Done, &r.Archived, &r.Paused, &r.Failed, &r.Linked, &magnet, &active, &r.Name, &r.Path)
	r.Scoped = Magnet(magnet) || Magnet(active)
	b.add(r)
	return err
}

func (b *batch) drive(rows *sql.Rows) error {
	r := Source{Drive: true}
	var id, index string
	err := rows.Scan(&r.Owner, &r.Hash, &index, &r.Size, &r.Started, &r.Completed, &r.Done, &r.Archived, &r.Gone, &r.Requested, &r.SeedLink, &r.Failed, &r.Scoped, &id, &r.Name)
	if err != nil {
		return err
	}
	i, err := strconv.Atoi(index)
	if err != nil || i < 0 {
		return nil
	}
	r.Index = i
	if b.read != nil && !r.Done {
		r.Bytes, _ = b.read(id)
	}
	b.add(r)
	return err
}

func (b *batch) ledger(rows *sql.Rows) error {
	var g goal
	var data, initial, incomplete []byte
	var selected, pending pgtype.FlatArray[int32]
	types := pgtype.NewMap()
	err := rows.Scan(&g.Owner, &g.Hash, types.SQLScanner(&selected), types.SQLScanner(&pending),
		&initial, &incomplete, &g.Whole, &g.LastValid, &g.Continuity, &data, &g.Generation, &g.Total, &g.Size, &g.Seconds, &g.Uploaded, &g.Unknown, &g.Eligible, &g.Warned,
		&g.Met, &g.Until, &g.Growth, &g.Stopped, &g.Removed, &g.Reason)
	if err != nil {
		return err
	}
	for _, i := range selected {
		g.Selected = append(g.Selected, int(i))
	}
	for _, i := range pending {
		g.Pending = append(g.Pending, int(i))
	}
	if err := json.Unmarshal(initial, &g.Initial); err != nil {
		return err
	}
	if err := json.Unmarshal(incomplete, &g.Incomplete); err != nil {
		return err
	}
	g.packed = data
	g.Progress, err = decode(data)
	b.goals[g.Key] = &g
	return err
}

func (b *batch) load(ctx context.Context, tx *sql.Tx, write bool) error {
	b.goals = map[Key]*goal{}
	b.sources = map[Key][]Source{}
	if err := b.loadRows(ctx, tx, localSQL, b.local); err != nil {
		return err
	}
	if err := b.loadRows(ctx, tx, driveSQL, b.drive); err != nil {
		return err
	}
	if write && b.hashes == nil {
		hashes := map[string]bool{}
		for k := range b.sources {
			hashes[k.Hash] = true
		}
		if err := Lock(ctx, tx, slices.Collect(maps.Keys(hashes))); err != nil {
			return err
		}
	}
	ledger := ledgerSQL
	if write {
		ledger += " FOR UPDATE"
	}
	return b.loadRows(ctx, tx, ledger, b.ledger)
}

func (b *batch) loadRows(ctx context.Context, tx *sql.Tx, query string, scan func(*sql.Rows) error) error {
	rows, err := tx.QueryContext(ctx, query, b.owner, b.hashes)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (b *batch) discardExpired(now time.Time) {
	maps.DeleteFunc(b.goals, func(_ Key, g *goal) bool { return expired(g, now) })
}

func (b *batch) include(proofs map[Key]Proof) {
	for k, rows := range b.sources {
		if b.goals[k] != nil || !slices.ContainsFunc(rows, func(r Source) bool { return !r.Gone || r.Done || r.Bytes > 0 }) {
			continue
		}
		if proofs[k].Amigos || slices.ContainsFunc(rows, func(r Source) bool { return r.Scoped }) {
			b.goals[k] = &goal{Key: k, Progress: progress{}, Generation: 1, Unknown: true}
		}
	}
}

const saveSQL = `INSERT INTO seed_goals SELECT * FROM jsonb_populate_recordset(NULL::seed_goals,$1)
 ORDER BY user_id,info_hash ON CONFLICT(user_id,info_hash) DO UPDATE SET
 (whole_earned,last_valid_at,continuity,initial_incomplete,initial_complete,selected,pending,progress,generation,torrent_bytes,selected_bytes,seeded_seconds,uploaded_bytes,history_unknown,
 uncertain,eligible,met_at,credited_until,progress_at,stopped_since,removed_at,warned,reason)=
 (excluded.whole_earned,excluded.last_valid_at,excluded.continuity,excluded.initial_incomplete,excluded.initial_complete,excluded.selected,excluded.pending,excluded.progress,excluded.generation,excluded.torrent_bytes,excluded.selected_bytes,
 excluded.seeded_seconds,excluded.uploaded_bytes,excluded.history_unknown,excluded.uncertain,excluded.eligible,
 excluded.met_at,excluded.credited_until,excluded.progress_at,excluded.stopped_since,excluded.removed_at,excluded.warned,excluded.reason)
 WHERE seed_goals IS DISTINCT FROM excluded`

func size(n int64) any {
	if n > 0 {
		return n
	}
	return nil
}

func save(ctx context.Context, tx *sql.Tx, goals map[Key]*goal) error {
	if len(goals) == 0 {
		return nil
	}
	records := make([]map[string]any, 0, len(goals))
	for _, g := range goals {
		records = append(records, map[string]any{
			"whole_earned": g.Whole, "last_valid_at": g.LastValid, "continuity": g.Continuity, "initial_incomplete": append([]int64{}, g.Incomplete...),
			"initial_complete": append([]int64{}, g.Initial...), "user_id": g.Owner, "info_hash": g.Hash, "selected": append([]int{}, g.Selected...), "pending": append([]int{}, g.Pending...),
			"progress": "\\x" + hex.EncodeToString(g.blob()), "generation": g.Generation,
			"torrent_bytes": size(g.Total), "selected_bytes": size(g.Size), "seeded_seconds": g.Seconds, "uploaded_bytes": g.Uploaded,
			"history_unknown": g.Unknown, "uncertain": g.Eligible == 1, "eligible": g.Eligible, "met_at": g.Met, "credited_until": g.Until,
			"progress_at": g.Growth, "stopped_since": g.Stopped, "removed_at": g.Removed, "warned": g.Warned, "reason": g.Reason})
	}
	data, err := json.Marshal(records)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, saveSQL, data)
	return err
}

// Lock also serializes first sight, when there isn't a ledger row to lock yet.
func Lock(ctx context.Context, tx *sql.Tx, hashes []string) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(h,47)) FROM
 (SELECT DISTINCT unnest($1::text[]) h ORDER BY 1) ordered`, hashes)
	return err
}

func (b *batch) apply(changes []Source) {
	for _, r := range changes {
		if r.Gone {
			b.add(r)
		}
	}
	proofs := map[Key]Proof{}
	for _, r := range changes {
		if r.Scoped {
			proofs[r.Key] = Proof{Amigos: true}
		}
	}
	b.include(proofs)
	seen := b.observedDownloads()
	for _, r := range changes {
		if g := b.goals[r.Key]; g != nil {
			g.applyChange(r, seen)
			b.attachFiles(r)
		}
	}
}

func (g *goal) applyChange(r Source, seen map[int64]bool) {
	if r.Total > 0 {
		g.Total = r.Total
	}
	if (r.Activation || r.Initial) && !seen[r.DownloadID] {
		g.keepActivation(r.DownloadID, r.Initial)
		seen[r.DownloadID] = true
	}
}

func (b *batch) attachFiles(r Source) {
	if r.Files == nil {
		return
	}
	for i, s := range b.sources[r.Key] {
		if s.DownloadID == r.DownloadID {
			b.sources[r.Key][i].Files = r.Files
			return
		}
	}
}

func Record(ctx context.Context, tx *sql.Tx, changes []Source, read func(string) (int64, bool)) error {
	keys := map[Key]bool{}
	hashes := map[string]bool{}
	for _, r := range changes {
		if validHash.MatchString(r.Hash) {
			keys[r.Key] = true
			hashes[r.Hash] = true
		}
	}
	if len(keys) == 0 {
		return nil
	}
	b := batch{hashes: slices.Collect(maps.Keys(hashes)), read: read}
	if err := Lock(ctx, tx, b.hashes); err != nil {
		return err
	}
	if needed, err := needsGoalLoad(ctx, tx, changes); err != nil || !needed {
		return err
	}
	if err := b.load(ctx, tx, true); err != nil {
		return err
	}
	now := time.Now()
	b.discardExpired(now)
	b.apply(changes)
	for k, g := range b.goals {
		if !keys[k] {
			delete(b.goals, k)
			continue
		}
		fold(g, b.sources[k], Proof{}, now)
		if g.met() || g.Removed != nil {
			g.state(nil, false, now)
		} else {
			g.Met = nil
		}
	}
	return save(ctx, tx, b.goals)
}

func Drive(ctx context.Context, tx *sql.Tx, k Key, read func(string) (int64, bool)) error {
	k.Hash = strings.ToLower(k.Hash)
	return Record(ctx, tx, []Source{{Key: k}}, read)
}

func containsIndex(sorted []int, i int) bool { _, ok := slices.BinarySearch(sorted, i); return ok }

// VerifyDrive settles the generation in the close transaction. Do not rebuild
// a pack's source list, selection or progress blob once for every file.
func VerifyDrive(ctx context.Context, tx *sql.Tx, r Source) error {
	if !validHash.MatchString(r.Hash) || r.Index < 0 || r.Index > 2147483647 || !r.qualifies() {
		return nil
	}
	if err := Lock(ctx, tx, []string{r.Hash}); err != nil {
		return err
	}
	var whole, prior bool
	err := tx.QueryRowContext(ctx, `SELECT whole_earned OR EXISTS(SELECT 1 FROM seed_goal_indices WHERE user_id=$1 AND info_hash=$2 AND file_index=-2),
 EXISTS(SELECT 1 FROM seed_goal_indices WHERE user_id=$1 AND info_hash=$2)
 FROM seed_goals WHERE user_id=$1 AND info_hash=$2 AND (removed_at IS NULL OR removed_at>now()-interval '14 days') FOR UPDATE`, r.Owner, r.Hash).Scan(&whole, &prior)
	if err == sql.ErrNoRows {
		return firstDrive(ctx, tx, r.Key)
	}
	if err != nil {
		return err
	}
	if whole {
		_, err = tx.ExecContext(ctx, `UPDATE seed_goals SET removed_at=NULL WHERE user_id=$1 AND info_hash=$2`, r.Owner, r.Hash)
		return err
	}
	_, err = tx.ExecContext(ctx, verifyIndexSQL, r.Owner, r.Hash, r.Index, prior, r.reason())
	return err
}

const verifyIndexSQL = `WITH added AS (
 INSERT INTO seed_goal_indices VALUES($1,$2,$3) ON CONFLICT DO NOTHING RETURNING 1
), change AS (SELECT EXISTS(SELECT 1 FROM added) AS fresh)
UPDATE seed_goals SET removed_at=NULL, eligible=2, uncertain=false,
 generation=generation+CASE WHEN fresh AND $4 THEN 1 ELSE 0 END,
 seeded_seconds=CASE WHEN fresh THEN 0 ELSE seeded_seconds END,
 uploaded_bytes=CASE WHEN fresh THEN 0 ELSE uploaded_bytes END,
 history_unknown=history_unknown AND NOT (fresh AND $4),
 met_at=CASE WHEN fresh THEN NULL ELSE met_at END,
 credited_until=CASE WHEN fresh THEN NULL ELSE credited_until END,
 last_valid_at=CASE WHEN fresh THEN NULL ELSE last_valid_at END,
 stopped_since=CASE WHEN fresh THEN NULL ELSE stopped_since END,
 warned=CASE WHEN fresh THEN 0 ELSE warned END,
 progress_at=CASE WHEN fresh THEN now() ELSE progress_at END,
 reason=CASE WHEN fresh THEN $5 ELSE reason END
 FROM change WHERE user_id=$1 AND info_hash=$2`

// Bootstrap only a scoped owner. A non-Amigos pack must not cause repeated
// full publication scans just because it never gets a ledger row.
func firstDrive(ctx context.Context, tx *sql.Tx, k Key) error {
	var scoped bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM publication_tracker_domains WHERE owner_id=$1 AND info_hash=$2
 AND (lower(domain)='amigos-share.club' OR lower(domain) LIKE '%.amigos-share.club'))`, k.Owner, k.Hash).Scan(&scoped)
	if err != nil {
		return err
	}
	if !scoped {
		rows, err := tx.QueryContext(ctx, `SELECT magnet,active_magnet FROM downloads WHERE user_id=$1 AND info_hash IN ($2,$3) AND NOT keep_seeding`, k.Owner, k.Hash, strings.ToUpper(k.Hash))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var magnet, active string
			if err := rows.Scan(&magnet, &active); err != nil {
				return err
			}
			scoped = scoped || Magnet(magnet) || Magnet(active)
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	if !scoped {
		return nil
	}
	return Drive(ctx, tx, k, nil)
}
