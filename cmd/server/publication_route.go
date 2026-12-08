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
	if err != nil || r.progress == nil {
		return body, err
	}
	return r.progress.track(sourcePath, body), nil
}

// publicationProgress counts the bytes read from each source body this node
// has open: the live progress the user routes report. A finished body's
// counter is removed.
type publicationProgress struct {
	mu   sync.Mutex
	read map[string]*atomic.Int64
}

func newPublicationProgress() *publicationProgress {
	return &publicationProgress{read: map[string]*atomic.Int64{}}
}

// BytesRead implements handlers.PublicationProgress.
func (p *publicationProgress) BytesRead(sourcePath string) (int64, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	n, ok := p.read[sourcePath]
	if !ok {
		return 0, false
	}
	return n.Load(), true
}

func (p *publicationProgress) track(sourcePath string, body publicationintent.ProvenBody) publicationintent.ProvenBody {
	n := &atomic.Int64{}
	p.mu.Lock()
	p.read[sourcePath] = n
	p.mu.Unlock()
	return &countedBody{ProvenBody: body, n: n, done: func() {
		p.mu.Lock()
		if p.read[sourcePath] == n {
			delete(p.read, sourcePath)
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

func (b *countedBody) Close() error {
	err := b.ProvenBody.Close()
	b.once.Do(b.done)
	return err
}

var errSwarmDisabled = errors.New("publication: direct (swarm) publication is disabled on this node")
