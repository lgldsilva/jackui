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
// created for this one: when the node's cache lacks the torrent, it fetches
// the metainfo by infohash alone (a bare magnet: DHT and peers, no tracker,
// so nothing the requester typed is dialled from here) and reads the cache
// again. What the document says is still judged by Admit against the
// journaled origin; the infohash binds it to the info dict.
type ResolvingMetainfo struct {
	Store    MetainfoStore
	Resolver MetainfoResolver
	// Timeout bounds one fetch; zero means DefaultResolveTimeout.
	Timeout time.Duration
}

// Metainfo implements MetainfoStore. A failed fetch stays ErrNoMetainfo:
// the intent survives it and is retried.
func (r ResolvingMetainfo) Metainfo(ctx context.Context, infoHash metainfo.Hash) ([]byte, error) {
	doc, err := r.Store.Metainfo(ctx, infoHash)
	if err == nil || !errors.Is(err, ErrNoMetainfo) || r.Resolver == nil {
		return doc, err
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
