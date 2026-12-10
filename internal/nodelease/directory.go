package nodelease

import (
	"context"
	"time"
)

// NodeStatus is what may be shown of a known node: its identity, whether a
// live instance holds it now (judged on the database clock) and when it last
// renewed. The instance id and epoch stay private: they are fencing inputs.
type NodeStatus struct {
	ID       string
	Online   bool
	LastSeen time.Time
}

// MaxListed bounds List: the deployment has a handful of nodes; a table
// grown past this is not something to render in a picker.
const MaxListed = 64

const (
	qListNodes = `SELECT node_id, lease_expires_at > clock_timestamp(), renewed_at
	 FROM node_instances ORDER BY node_id LIMIT $1`
	qNodeKnown = `SELECT EXISTS (SELECT 1 FROM node_instances WHERE node_id = $1)`
)

// List returns every node that ever held a lease, by id. A node row is kept
// after Release (0018), so a stopped node is listed offline, not dropped.
func (s *Store) List(ctx context.Context) ([]NodeStatus, error) {
	if !s.valid() || ctx == nil {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, qListNodes, MaxListed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NodeStatus{}
	for rows.Next() {
		var n NodeStatus
		if err := rows.Scan(&n.ID, &n.Online, &n.LastSeen); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// Known reports whether id names a node that ever held a lease. An unknown
// or malformed id is false, never an error: the caller refuses it.
func (s *Store) Known(ctx context.Context, id string) (bool, error) {
	if !s.valid() || ctx == nil {
		return false, ErrInvalid
	}
	if !ValidNodeID(id) {
		return false, nil
	}
	var ok bool
	err := s.db.QueryRowContext(ctx, qNodeKnown, id).Scan(&ok)
	return ok, err
}
