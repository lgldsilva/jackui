package main

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// publicationViewer owns the viewer lease the publication holds on a torrent.
const publicationViewer = streamer.BackgroundViewer

const publicationActivateTimeout = 90 * time.Second

// publicationLeaseRenew renews the viewer lease well inside the streamer's
// lease TTL (2h by default) and idle timeout.
const publicationLeaseRenew = 5 * time.Minute

var errTorrentInactive = errors.New("publication: the torrent could not be activated on this node")

// torrentActivator is the node's torrent client (streamer.Streamer).
type torrentActivator interface {
	EnsureActive(ctx context.Context, magnet string) (metainfo.Hash, error)
	AcquireViewerFor(h metainfo.Hash, owner string)
	ReleaseViewerFor(h metainfo.Hash, owner string) (bool, bool)
	// OfferFile lets the loopback peer read a file whose seed was stopped or
	// archived, until release is called.
	OfferFile(h metainfo.Hash, index int) (release func())
	// ResolveMetainfo caches a torrent's metainfo without downloading it
	// (direct publication).
	ResolveMetainfo(ctx context.Context, magnet string) (metainfo.Hash, error)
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
	// renewEvery is the lease renewal period; zero means publicationLeaseRenew.
	renewEvery time.Duration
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
	hide := s.torrents.OfferFile(h, origin.FileIndex)
	stop := s.renew(h)
	release := func() {
		stop()
		hide()
		s.torrents.ReleaseViewerFor(h, publicationViewer)
	}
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

// SourceError forwards the body's source failure (see countedBody).
func (b *heldBody) SourceError() error { return sourceError(b.ProvenBody) }

// ResumeTo forwards a resume to the wrapped body (see countedBody).
func (b *heldBody) ResumeTo(ctx context.Context, offset int64) (int64, error) {
	return resumeBody(ctx, b.ProvenBody, offset)
}

func (b *heldBody) Close() error {
	b.once.Do(func() {
		b.err = b.ProvenBody.Close()
		b.release()
	})
	return b.err
}

// renew keeps the lease fresh until the returned stop is called: the body
// reads through the loopback peer, which never renews it. Acquire then
// Release stamps the lease and leaves the count unchanged.
func (s activatingStager) renew(h metainfo.Hash) (stop func()) {
	every := s.renewEvery
	if every <= 0 {
		every = publicationLeaseRenew
	}
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				s.torrents.AcquireViewerFor(h, publicationViewer)
				s.torrents.ReleaseViewerFor(h, publicationViewer)
			}
		}
	}()
	return func() { close(done); <-finished }
}
