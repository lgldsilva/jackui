package publicationrequest

import (
	"context"
	"errors"
	"strings"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/nodelease"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

var (
	// ErrUnknownNode: the requested node cannot be picked (it never announced
	// direct publication, turned it off, or was retired), so no worker would
	// ever claim the intent.
	ErrUnknownNode = errors.New("publicationrequest: unknown target node")
	// ErrOtherNode: the file is already being published to that destination
	// on another node than the one picked.
	ErrOtherNode = errors.New("publicationrequest: already being published on another node")
)

// NodeDirectory says whether a node id names a pickable node, and shares the
// .torrent of an intent created for another node (publicationnodes.Store).
type NodeDirectory interface {
	Known(ctx context.Context, id string) (bool, error)
	PutMetainfo(ctx context.Context, infoHash metainfo.Hash, doc []byte) error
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

func (p placement) intentPlacement() publicationintent.Placement {
	return publicationintent.Placement{Node: p.node, Target: p.targetOf()}
}

// share hands the .torrent to the picked node when it is not this one, so
// it needs no metadata fetch of its own.
func (s *Service) share(ctx context.Context, at placement, t target) error {
	if !at.remote {
		return nil
	}
	return s.cfg.Nodes.PutMetainfo(ctx, t.hash, t.doc)
}

// existingDirect resolves a direct request whose intent already exists. A
// cancelled one is staged again on the placement asked for now (possibly
// another node); a live one stays where it runs, but a pick of another node
// is refused (ErrOtherNode) instead of being silently ignored. A finished
// one, or a non-swarm one asked for automatically, is returned as is.
func (s *Service) existingDirect(ctx context.Context, userID int64, id string, at placement) (publicationintent.Intent, error) {
	existing, err := s.cfg.Intents.Get(ctx, id)
	if err != nil || existing.OwnerID != userID || !IsSwarmSource(existing.SourcePath) {
		if err == nil && existing.OwnerID == userID && at.remote && existing.State != publicationintent.RemoteVerified {
			return publicationintent.Intent{}, ErrOtherNode
		}
		return s.existingIntent(ctx, userID, id)
	}
	if existing.State == publicationintent.Failed {
		again, rerr := s.cfg.Intents.RestageOn(ctx, userID, id, at.intentPlacement())
		if !errors.Is(rerr, publicationintent.ErrConflict) {
			return again, rerr
		}
		return s.existingIntent(ctx, userID, id)
	}
	if at.picked && existing.SourceNodeID != at.node && existing.State != publicationintent.RemoteVerified {
		return publicationintent.Intent{}, ErrOtherNode
	}
	return existing, nil
}
