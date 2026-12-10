package publicationrequest

import (
	"context"
	"errors"
	"strings"

	"github.com/lgldsilva/jackui/internal/nodelease"
)

// ErrUnknownNode: the requested node never ran the publication pipeline
// (it holds no node lease row), so no worker could ever claim the intent.
var ErrUnknownNode = errors.New("publicationrequest: unknown target node")

// NodeDirectory says whether a node id names a node that runs publication
// (nodelease.Store.Known).
type NodeDirectory interface {
	Known(ctx context.Context, id string) (bool, error)
}

// placement is where a direct publication runs: node claims it (it becomes
// the intent's source node), picked records that the user chose it, and
// remote that it is not this node.
type placement struct {
	node   string
	picked bool
	remote bool
}

// place resolves the requested target node. "" is automatic: this node, as
// before node picking. Another node must be known, or the intent would be
// stranded on a node that never claims it.
func (s *Service) place(ctx context.Context, target string) (placement, error) {
	target = strings.TrimSpace(target)
	switch {
	case target == "":
		return placement{node: s.cfg.NodeID}, nil
	case target == s.cfg.NodeID:
		return placement{node: target, picked: true}, nil
	case !nodelease.ValidNodeID(target):
		return placement{}, ErrInvalid
	case s.cfg.Nodes == nil:
		return placement{}, ErrUnknownNode
	}
	ok, err := s.cfg.Nodes.Known(ctx, target)
	if err != nil {
		return placement{}, err
	}
	if !ok {
		return placement{}, ErrUnknownNode
	}
	return placement{node: target, picked: true, remote: true}, nil
}

// targetOf is the TargetNodeID an intent records for p ("" = automatic).
func (p placement) targetOf() string {
	if p.picked {
		return p.node
	}
	return ""
}
