package main

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/handlers"
	"github.com/lgldsilva/jackui/internal/publicationbridge"
	"github.com/lgldsilva/jackui/internal/publicationnodes"
)

const publicationAnnounceTimeout = 5 * time.Second

// requestDeps are the request service's links to the rest of the node: its
// torrent client (metainfo resolution) and the shared node state.
type requestDeps struct {
	torrents torrentActivator
	shared   *publicationnodes.Store
	// sourceAllowed is the access policy's say on a completed file (nil: none).
	sourceAllowed func(ctx context.Context, userID int64, path string) (bool, error)
}

// stagerMetainfo is where the stagers read a torrent's metainfo: the node's
// cache, plus (swarm only) the document another node shared when it created
// the intent for this one, then a fetch by infohash.
type stagerMetainfo struct {
	dir      publicationbridge.DirMetainfo
	shared   *publicationnodes.Store
	resolver publicationbridge.MetainfoResolver
}

func (m stagerMetainfo) swarm() publicationbridge.MetainfoStore {
	r := publicationbridge.ResolvingMetainfo{Store: m.dir, Resolver: m.resolver}
	if m.shared != nil {
		r.Shared = m.shared
	}
	return r
}

// announcePublicationNode records what this node can run (direct on/off), so
// only a node that can run a swarm intent is offered in the picker. A failed
// announce only keeps the node out of the picker; nil when the store cannot
// be built.
func announcePublicationNode(db *sql.DB, p config.PublicationConfig) *publicationnodes.Store {
	shared, err := publicationnodes.New(db)
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), publicationAnnounceTimeout)
	defer cancel()
	if err := shared.Announce(ctx, p.NodeID, p.DirectEnabled()); err != nil {
		slog.Warn("publication: could not announce this node", "node", p.NodeID, "err", err)
	}
	return shared
}

// directNodes is the node directory the picker lists, only where direct
// publication (the only kind that may run on another node) is on.
func directNodes(p config.PublicationConfig, nodes *publicationnodes.Store) *publicationnodes.Store {
	if !p.DirectEnabled() {
		return nil
	}
	return nodes
}

// publicationNodesOf keeps a nil store a nil interface (route not mounted).
func publicationNodesOf(s *publicationnodes.Store) handlers.PublicationNodes {
	if s == nil {
		return nil
	}
	return s
}

// publicationThrottlesOf keeps a nil store a nil interface (no notice).
func publicationThrottlesOf(s *publicationnodes.Store) handlers.PublicationThrottles {
	if s != nil {
		return s
	}
	return nil
}
