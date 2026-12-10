// Package publicationnodes is what the nodes of a multi-node deployment
// share about direct (swarm → Drive) publication (migration 0031): which
// node may be picked to run one, and the .torrent a node resolved for an
// intent it created for another node.
package publicationnodes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/nodelease"
	"github.com/lgldsilva/jackui/internal/publicationbridge"
	"github.com/lgldsilva/jackui/internal/publicationpieces"
)

var ErrInvalid = errors.New("publicationnodes: invalid argument")

// Node is what may be shown of a pickable node: its identity, whether a live
// instance holds its lease now (database clock) and when it last renewed.
// The instance id and epoch stay private: they are fencing inputs.
type Node struct {
	ID       string
	Online   bool
	LastSeen time.Time
}

// MaxListed bounds List: a picker of a handful of nodes.
const MaxListed = 64

// pickable: the node announced direct publication and renewed its lease in
// the last 30 days (a retired node drops out of the picker).
const pickable = `FROM node_instances n JOIN publication_nodes p ON p.node_id = n.node_id
 WHERE p.direct_enabled AND n.renewed_at > clock_timestamp() - interval '30 days'`

const (
	qAnnounce = `INSERT INTO publication_nodes (node_id, direct_enabled, announced_at)
	 VALUES ($1, $2, clock_timestamp())
	 ON CONFLICT (node_id) DO UPDATE SET direct_enabled = EXCLUDED.direct_enabled, announced_at = EXCLUDED.announced_at`
	qList = `SELECT n.node_id, n.lease_expires_at > clock_timestamp(), n.renewed_at ` + pickable +
		` ORDER BY n.node_id LIMIT $1`
	qKnown      = `SELECT EXISTS (SELECT 1 ` + pickable + ` AND n.node_id = $1)`
	qPutDoc     = `INSERT INTO publication_shared_metainfo (info_hash, doc) VALUES ($1, $2) ON CONFLICT (info_hash) DO NOTHING`
	qGetDoc     = `SELECT doc FROM publication_shared_metainfo WHERE info_hash = $1`
	minDocBytes = 1
)

// Store keeps the shared node state in PostgreSQL.
type Store struct{ db *sql.DB }

func New(db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, ErrInvalid
	}
	return &Store{db: db}, nil
}

func (s *Store) valid() bool { return s != nil && s.db != nil }

// Announce records whether nodeID runs direct publication; each node calls
// it at start, so turning direct off takes the node out of the picker.
func (s *Store) Announce(ctx context.Context, nodeID string, direct bool) error {
	if !s.valid() || ctx == nil || !nodelease.ValidNodeID(nodeID) {
		return ErrInvalid
	}
	_, err := s.db.ExecContext(ctx, qAnnounce, nodeID, direct)
	return err
}

// List returns the pickable nodes, by id.
func (s *Store) List(ctx context.Context) ([]Node, error) {
	if !s.valid() || ctx == nil {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, qList, MaxListed) // NOSONAR: go:S2077 — compile-time constant query, every value is a bind parameter
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Node{}
	for rows.Next() {
		var n Node
		if err := rows.Scan(&n.ID, &n.Online, &n.LastSeen); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// Known reports whether id names a pickable node. A malformed id is false,
// never an error: the caller refuses it.
func (s *Store) Known(ctx context.Context, id string) (bool, error) {
	if !s.valid() || ctx == nil {
		return false, ErrInvalid
	}
	if !nodelease.ValidNodeID(id) {
		return false, nil
	}
	var ok bool
	err := s.db.QueryRowContext(ctx, qKnown, id).Scan(&ok) // NOSONAR: go:S2077 — compile-time constant query, every value is a bind parameter
	return ok, err
}

// PutMetainfo shares the .torrent of infoHash with the other nodes (first
// write wins: every document of one infohash carries the same info dict).
func (s *Store) PutMetainfo(ctx context.Context, infoHash metainfo.Hash, doc []byte) error {
	if !s.valid() || ctx == nil || len(doc) < minDocBytes || int64(len(doc)) > publicationpieces.MaxMetainfoBytes {
		return ErrInvalid
	}
	_, err := s.db.ExecContext(ctx, qPutDoc, infoHash.HexString(), doc)
	return err
}

// Metainfo implements publicationbridge.MetainfoStore over the shared
// documents; a missing one is publicationbridge.ErrNoMetainfo (the intent
// survives it and is retried).
func (s *Store) Metainfo(ctx context.Context, infoHash metainfo.Hash) ([]byte, error) {
	if !s.valid() || ctx == nil {
		return nil, ErrInvalid
	}
	var doc []byte
	err := s.db.QueryRowContext(ctx, qGetDoc, infoHash.HexString()).Scan(&doc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s is not shared", publicationbridge.ErrNoMetainfo, infoHash.HexString())
	}
	return doc, err
}
