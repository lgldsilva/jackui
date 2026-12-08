package publicationintent

import (
	"context"
	"strings"

	"github.com/lgldsilva/jackui/internal/nodelease"
)

// SourceRef is the tuple a ProvenStager is asked to bind: the node, the
// staged path and the asset version an intent names as its source.
type SourceRef struct {
	NodeID       string
	Path         string
	AssetID      string
	AssetVersion string
}

// OriginForSource returns the admitted torrent_v1_pieces origin persisted
// (at Create, migration 0016) for the intents that name ref as their source.
// It is how a production ProvenStager binds its tuple to one immutable,
// admitted source: the origin comes from the journal, never from the caller.
//
// Fails closed: an invalid ref is ErrInvalid; no pieces intent naming ref is
// ErrNotFound; intents naming ref with DIFFERENT origins are
// ErrSourceMismatch (the tuple does not identify one source, so none is
// chosen).
func (s *Store) OriginForSource(ctx context.Context, ref SourceRef) (OriginIdentity, error) {
	if !s.valid() || ctx == nil || !nodelease.ValidNodeID(ref.NodeID) || strings.TrimSpace(ref.Path) == "" ||
		strings.TrimSpace(ref.AssetID) == "" || strings.TrimSpace(ref.AssetVersion) == "" {
		return OriginIdentity{}, ErrInvalid
	}
	// One row per distinct origin, at most two: one is the answer, a second is
	// the refusal. min() only feeds scanOrigin's floor checks on the journal.
	rows, err := s.db.QueryContext(ctx, `SELECT min(o.intent_id), min(o.owner_id), o.info_hash, o.file_index, o.file_offset, o.file_length
	 FROM publication_intents i JOIN publication_intent_origins o ON o.intent_id = i.id
	 WHERE i.evidence_mode = $5 AND i.source_node_id = $1 AND i.source_path = $2 AND i.asset_id = $3 AND i.asset_version = $4
	 GROUP BY o.info_hash, o.file_index, o.file_offset, o.file_length LIMIT 2`,
		ref.NodeID, ref.Path, ref.AssetID, ref.AssetVersion, EvidenceTorrentV1Pieces)
	if err != nil {
		return OriginIdentity{}, err
	}
	defer rows.Close()
	var found *OriginIdentity
	for rows.Next() {
		o, err := scanOrigin(rows)
		if err != nil {
			return OriginIdentity{}, err
		}
		if found != nil && *found != o {
			return OriginIdentity{}, ErrSourceMismatch
		}
		found = &o
	}
	if err := rows.Err(); err != nil {
		return OriginIdentity{}, err
	}
	if found == nil {
		return OriginIdentity{}, ErrNotFound
	}
	return *found, nil
}
