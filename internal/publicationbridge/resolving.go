package publicationbridge

import (
	"context"
	"errors"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

// MetainfoResolver fetches a torrent's metainfo into the node's cache
// without requesting content (streamer.Streamer.ResolveMetainfo).
type MetainfoResolver interface {
	ResolveMetainfo(ctx context.Context, magnet string) (metainfo.Hash, error)
}

// DefaultResolveTimeout bounds one ResolvingMetainfo fetch.
const DefaultResolveTimeout = 90 * time.Second

// ResolvingMetainfo is a MetainfoStore for swarm intents another node
// created for this one. When the node's cache lacks the torrent it reads the
// document the creating node shared (Shared), and only then fetches the
// metainfo by infohash alone (a bare magnet: DHT and peers, no tracker, so
// nothing the requester typed is dialled from here). What a document says is
// still judged by Admit against the journaled origin; the infohash binds it
// to the info dict.
type ResolvingMetainfo struct {
	Store MetainfoStore
	// Shared holds documents other nodes resolved (nil: none).
	Shared   MetainfoStore
	Resolver MetainfoResolver
	// Timeout bounds one fetch; zero means DefaultResolveTimeout.
	Timeout time.Duration
}

// Metainfo implements MetainfoStore. A failed fetch stays ErrNoMetainfo:
// the intent survives it and is retried.
func (r ResolvingMetainfo) Metainfo(ctx context.Context, infoHash metainfo.Hash) ([]byte, error) {
	doc, err := r.Store.Metainfo(ctx, infoHash)
	if err == nil || !errors.Is(err, ErrNoMetainfo) {
		return doc, err
	}
	if r.Shared != nil {
		if shared, serr := r.Shared.Metainfo(ctx, infoHash); serr == nil {
			return shared, nil
		}
	}
	if r.Resolver == nil {
		return nil, err
	}
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = DefaultResolveTimeout
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	got, rerr := r.Resolver.ResolveMetainfo(rctx, "magnet:?xt=urn:btih:"+infoHash.HexString())
	cancel()
	if rerr != nil || got != infoHash {
		return nil, err
	}
	return r.Store.Metainfo(ctx, infoHash)
}
