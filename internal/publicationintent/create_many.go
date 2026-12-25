package publicationintent

import (
	"context"
	"database/sql"
	"strings"
)

// MaxCreateMany bounds one CreateMany call: each row takes a transaction-
// scoped advisory lock (0021), which counts against the server's shared
// lock table until the commit.
const MaxCreateMany = 250

const (
	qInsertIntents = `INSERT INTO publication_intents
	(id,idempotency_key,owner_id,source_node_id,source_path,asset_id,asset_version,destination_id,target_account_id,
	 content_size,content_digest_algorithm,content_digest,evidence_mode,state,revision,display_name,remote_dir,target_node_id)
	SELECT u.id,u.k,u.o,u.sn,u.sp,u.a,u.av,u.d,u.ta,u.cs,u.da,u.dg,u.em,'staged',1,u.dn,u.rd,NULLIF(u.tn,'')
	FROM unnest($1::text[],$2::text[],$3::bigint[],$4::text[],$5::text[],$6::text[],$7::text[],$8::text[],$9::text[],
	 $10::bigint[],$11::text[],$12::text[],$13::text[],$14::text[],$15::text[],$16::text[])
	 AS u(id,k,o,sn,sp,a,av,d,ta,cs,da,dg,em,dn,rd,tn)
	ON CONFLICT DO NOTHING RETURNING ` + intentColumns
	qInsertOrigins = `INSERT INTO publication_intent_origins
	 (intent_id, owner_id, info_hash, file_index, file_offset, file_length)
	 SELECT * FROM unnest($1::text[],$2::bigint[],$3::text[],$4::bigint[],$5::bigint[],$6::bigint[])`
)

// CreateMany is Create for up to MaxCreateMany torrent_v1_pieces intents in
// ONE transaction and two statements: each row and its origin are committed
// together, exactly as Create would commit them, or nothing is. It returns
// the created intents by id; an id missing from the map conflicted with an
// existing intent (Create's ErrConflict), which the caller resolves one by
// one. Any error (an invalid intent, a source bound to another origin, a
// lost connection) creates nothing: the caller then falls back to Create per
// intent to learn which one refused.
func (s *Store) CreateMany(ctx context.Context, ins []Intent) (map[string]Intent, error) {
	if !s.valid() || ctx == nil || len(ins) == 0 || len(ins) > MaxCreateMany {
		return nil, ErrInvalid
	}
	cols, byID, err := manyOf(ins)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := useFiles(ctx, tx); err != nil {
		return nil, err
	}
	created, err := insertIntents(ctx, tx, cols)
	if err != nil {
		return nil, privateFolder(err)
	}
	if len(created) > 0 {
		var o originColumns
		for id := range created {
			o.add(byID[id])
		}
		if _, err := tx.ExecContext(ctx, qInsertOrigins, o.ids, o.owners, o.hashes, o.indices, o.offsets, o.lengths); err != nil {
			return nil, sourceBound(err)
		}
	}
	if err := inheritOrder(ctx, tx, idsOf(created)); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	for id, out := range created {
		origin := *byID[id].Origin
		out.Origin = &origin
		created[id] = out
	}
	return created, nil
}

// manyOf validates the intents (pieces mode, a valid initial state, distinct
// ids) and lays them out as columns.
func manyOf(ins []Intent) (manyColumns, map[string]Intent, error) {
	cols := manyColumns{}
	byID := make(map[string]Intent, len(ins))
	for _, in := range ins {
		if in.EvidenceMode != EvidenceTorrentV1Pieces || !validInitial(in) {
			return cols, nil, ErrInvalid
		}
		if _, dup := byID[in.ID]; dup {
			return cols, nil, ErrInvalid
		}
		byID[in.ID] = in
		cols.add(in)
	}
	return cols, byID, nil
}

func insertIntents(ctx context.Context, tx *sql.Tx, c manyColumns) (map[string]Intent, error) {
	rows, err := tx.QueryContext(ctx, qInsertIntents, c.ids, c.keys, c.owners, c.sourceNodes, c.sourcePaths, c.assets, c.versions, // NOSONAR: go:S2077 — compile-time constant query, every value is a bind parameter
		c.destinations, c.accounts, c.sizes, c.algorithms, c.digests, c.modes, c.names, c.dirs, c.targets)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	created := map[string]Intent{}
	for rows.Next() {
		out, err := scanIntent(rows)
		if err != nil {
			return nil, err
		}
		created[out.ID] = out
	}
	return created, rows.Err()
}

// manyColumns are the intents' columns as parallel arrays (unnest's input).
type manyColumns struct {
	ids, keys, sourceNodes, sourcePaths, assets, versions, destinations, accounts []string
	algorithms, digests, modes, names, dirs, targets                              []string
	owners, sizes                                                                 []int64
}

func (c *manyColumns) add(in Intent) {
	c.ids = append(c.ids, in.ID)
	c.keys = append(c.keys, in.IdempotencyKey)
	c.owners = append(c.owners, in.OwnerID)
	c.sourceNodes = append(c.sourceNodes, in.SourceNodeID)
	c.sourcePaths = append(c.sourcePaths, in.SourcePath)
	c.assets = append(c.assets, in.AssetID)
	c.versions = append(c.versions, in.AssetVersion)
	c.destinations = append(c.destinations, in.DestinationID)
	c.accounts = append(c.accounts, in.TargetAccountID)
	c.sizes = append(c.sizes, in.ContentSize)
	c.algorithms = append(c.algorithms, strings.ToLower(in.DigestAlgorithm))
	c.digests = append(c.digests, strings.ToLower(in.ContentDigest))
	c.modes = append(c.modes, in.EvidenceMode)
	c.names = append(c.names, in.DisplayName)
	c.dirs = append(c.dirs, in.RemoteDir)
	c.targets = append(c.targets, in.TargetNodeID)
}

type originColumns struct {
	ids, hashes                       []string
	owners, indices, offsets, lengths []int64
}

func (o *originColumns) add(in Intent) {
	o.ids = append(o.ids, in.ID)
	o.owners = append(o.owners, in.OwnerID)
	o.hashes = append(o.hashes, in.Origin.InfoHash)
	o.indices = append(o.indices, int64(in.Origin.FileIndex))
	o.offsets = append(o.offsets, in.Origin.Offset)
	o.lengths = append(o.lengths, in.Origin.Length)
}

func idsOf(created map[string]Intent) []string {
	ids := make([]string, 0, len(created))
	for id := range created {
		ids = append(ids, id)
	}
	return ids
}
