package main

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// publicationViewer owns the viewer lease the publication holds on a torrent.
const publicationViewer = "publication"

const publicationActivateTimeout = 90 * time.Second

var errTorrentInactive = errors.New("publication: the torrent could not be activated on this node")

// torrentActivator is the node's torrent client (streamer.Streamer).
type torrentActivator interface {
	EnsureActive(ctx context.Context, magnet string) (metainfo.Hash, error)
	AcquireViewerFor(h metainfo.Hash, owner string)
	ReleaseViewerFor(h metainfo.Hash, owner string) (bool, bool)
}

type originResolver interface {
	OriginForSource(ctx context.Context, ref publicationintent.SourceRef) (publicationintent.OriginIdentity, error)
}

// activatingStager makes sure the node's own client holds the torrent the
// body reads from: a completed download is not kept active (only
// seed-tracker torrents are re-added at boot, and idle ones are dropped), so
// before each body it activates the torrent from its cached metainfo
// (cache-first, seeding in place from the completed file) and holds a viewer
// lease until the body closes. An unknown source is left to the stager,
// which refuses it.
type activatingStager struct {
	inner    publicationintent.ProvenStager
	origins  originResolver
	torrents torrentActivator
}

func (s activatingStager) OpenProvenBody(ctx context.Context, nodeID, sourcePath, assetID, assetVersion string) (publicationintent.ProvenBody, error) {
	origin, err := s.origins.OriginForSource(ctx, publicationintent.SourceRef{NodeID: nodeID, Path: sourcePath, AssetID: assetID, AssetVersion: assetVersion})
	if err != nil {
		return s.inner.OpenProvenBody(ctx, nodeID, sourcePath, assetID, assetVersion)
	}
	actx, cancel := context.WithTimeout(ctx, publicationActivateTimeout)
	h, err := s.torrents.EnsureActive(actx, "magnet:?xt=urn:btih:"+origin.InfoHash)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errTorrentInactive
	}
	s.torrents.AcquireViewerFor(h, publicationViewer)
	release := func() { s.torrents.ReleaseViewerFor(h, publicationViewer) }
	body, err := s.inner.OpenProvenBody(ctx, nodeID, sourcePath, assetID, assetVersion)
	if err != nil {
		release()
		return nil, err
	}
	return &heldBody{ProvenBody: body, release: release}, nil
}

type heldBody struct {
	publicationintent.ProvenBody
	release func()
	once    sync.Once
	err     error
}

func (b *heldBody) Close() error {
	b.once.Do(func() {
		b.err = b.ProvenBody.Close()
		b.release()
	})
	return b.err
}
