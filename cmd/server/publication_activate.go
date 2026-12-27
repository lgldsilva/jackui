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
	// ProtectedTorrent: the torrent is private or of a protected tracker, whose
	// upload total must never count what this node read from itself.
	ProtectedTorrent(h metainfo.Hash) bool
	ProtectedMagnet(magnet string) bool
	// ServeLoopback lets the loopback peer read a file (also one whose seed was
	// stopped or archived) until release is called; it refuses a protected torrent.
	ServeLoopback(h metainfo.Hash, index int, recorded ...string) (release func(), err error)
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
// lease until the body closes. A protected torrent is refused, before it is
// opened and again once its trackers are known. An unknown source is refused without
// retrying the lookup in the inner stager.
type activatingStager struct {
	inner        publicationintent.ProvenStager
	origins      originResolver
	torrents     torrentActivator
	loadRecorded func(context.Context, int64, string) ([]string, error)
	// renewEvery is the lease renewal period; zero means publicationLeaseRenew.
	renewEvery time.Duration
}

func (s activatingStager) OpenProvenBody(ctx context.Context, nodeID, sourcePath, assetID, assetVersion string) (publicationintent.ProvenBody, error) {
	origin, err := s.origins.OriginForSource(ctx, publicationintent.SourceRef{NodeID: nodeID, Path: sourcePath, AssetID: assetID, AssetVersion: assetVersion})
	if errors.Is(err, publicationintent.ErrNotFound) {
		return nil, publicationintent.ErrSourceMismatch
	}
	if err != nil {
		// Never left to the stager: asked again it could find the origin, and
		// the body would open unchecked.
		return nil, err
	}
	h, recorded, err := s.activate(ctx, origin.InfoHash)
	if err != nil {
		return nil, err
	}
	s.torrents.AcquireViewerFor(h, publicationViewer)
	hide, err := s.torrents.ServeLoopback(h, origin.FileIndex, recorded...)
	if err != nil {
		s.torrents.ReleaseViewerFor(h, publicationViewer)
		if errors.Is(err, streamer.ErrProtectedTorrent) {
			return nil, publicationintent.ErrProtectedSource
		}
		return nil, errTorrentInactive
	}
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

// activate opens the torrent, unless it is already known as protected.
func (s activatingStager) activate(ctx context.Context, infoHash string) (metainfo.Hash, []string, error) {
	var known metainfo.Hash
	if err := known.FromHexString(infoHash); err != nil {
		return metainfo.Hash{}, nil, publicationintent.ErrSourceMismatch
	}
	if s.torrents.ProtectedTorrent(known) {
		return metainfo.Hash{}, nil, publicationintent.ErrProtectedSource
	}
	var recorded []string
	if s.loadRecorded != nil {
		var err error
		recorded, err = s.loadRecorded(ctx, publicationintent.SourceOwner(ctx), infoHash)
		if err != nil {
			return metainfo.Hash{}, nil, err
		}
	}
	actx, cancel := context.WithTimeout(ctx, publicationActivateTimeout)
	defer cancel()
	h, err := s.torrents.EnsureActive(actx, "magnet:?xt=urn:btih:"+infoHash)
	if err != nil {
		if ctx.Err() != nil {
			return metainfo.Hash{}, nil, ctx.Err()
		}
		return metainfo.Hash{}, nil, errTorrentInactive
	}
	if h != known {
		return metainfo.Hash{}, nil, publicationintent.ErrSourceMismatch
	}
	return h, recorded, nil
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
