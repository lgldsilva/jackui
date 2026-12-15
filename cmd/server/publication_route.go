package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationrequest"
)

// sourceRouter sends a swarm source (publicationrequest.IsSwarmSource) to
// the swarm stager and everything else to the local one, which reads the
// node's own completed copy. A nil swarm stager refuses swarm sources.
type sourceRouter struct {
	local, swarm publicationintent.ProvenStager
	progress     *publicationProgress
}

func (r sourceRouter) OpenProvenBody(ctx context.Context, nodeID, sourcePath, assetID, assetVersion string) (publicationintent.ProvenBody, error) {
	inner := r.local
	if publicationrequest.IsSwarmSource(sourcePath) {
		if r.swarm == nil {
			return nil, errSwarmDisabled
		}
		inner = r.swarm
	}
	body, err := inner.OpenProvenBody(ctx, nodeID, sourcePath, assetID, assetVersion)
	id := publicationintent.IntentIDFrom(ctx)
	if err != nil || r.progress == nil || id == "" {
		return body, err
	}
	return r.progress.track(id, body), nil
}

// publicationProgress counts the bytes read from each upload body this node
// has open, per intent (publicationintent.WithIntentID): the live progress
// the user routes report, never another intent's even for the same file.
// A finished body's counter is removed.
type publicationProgress struct {
	mu   sync.Mutex
	read map[string]*atomic.Int64
}

func newPublicationProgress() *publicationProgress {
	return &publicationProgress{read: map[string]*atomic.Int64{}}
}

// BytesRead implements handlers.PublicationProgress.
func (p *publicationProgress) BytesRead(intentID string) (int64, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	n, ok := p.read[intentID]
	if !ok {
		return 0, false
	}
	return n.Load(), true
}

// all is every counter this node has open, by intent.
func (p *publicationProgress) all() map[string]int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make(map[string]int64, len(p.read))
	for id, n := range p.read {
		out[id] = n.Load()
	}
	return out
}

func (p *publicationProgress) track(intentID string, body publicationintent.ProvenBody) publicationintent.ProvenBody {
	n := &atomic.Int64{}
	p.mu.Lock()
	p.read[intentID] = n
	p.mu.Unlock()
	return &countedBody{ProvenBody: body, n: n, done: func() {
		p.mu.Lock()
		if p.read[intentID] == n {
			delete(p.read, intentID)
		}
		p.mu.Unlock()
	}}
}

type countedBody struct {
	publicationintent.ProvenBody
	n    *atomic.Int64
	once sync.Once
	done func()
}

func (b *countedBody) Read(p []byte) (int, error) {
	n, err := b.ProvenBody.Read(p)
	b.n.Add(int64(n))
	return n, err
}

// SourceError forwards the body's source failure (UploadObserved reads it
// through the sourceErrorer interface, which embedding would hide).
func (b *countedBody) SourceError() error { return sourceError(b.ProvenBody) }

// ResumeTo forwards a resume to the wrapped body (embedding would hide it)
// and counts the bytes it skipped as read: they are already on the remote.
func (b *countedBody) ResumeTo(ctx context.Context, offset int64) (int64, error) {
	n, err := resumeBody(ctx, b.ProvenBody, offset)
	b.n.Add(n)
	return n, err
}

func (b *countedBody) Close() error {
	err := b.ProvenBody.Close()
	b.once.Do(b.done)
	return err
}

var _ publicationintent.ResumableBody = (*countedBody)(nil)

var errSwarmDisabled = errors.New("publication: direct (swarm) publication is disabled on this node")

// resumeBody is the wrapped body's ResumeTo, or (0, nil) when it cannot
// resume (publicationintent.ResumableBody).
func resumeBody(ctx context.Context, body publicationintent.ProvenBody, offset int64) (int64, error) {
	if r, ok := body.(publicationintent.ResumableBody); ok {
		return r.ResumeTo(ctx, offset)
	}
	return 0, nil
}

// sourceError is the wrapped body's SourceError, or nil when it has none.
func sourceError(body publicationintent.ProvenBody) error {
	if s, ok := body.(interface{ SourceError() error }); ok {
		return s.SourceError()
	}
	return nil
}
