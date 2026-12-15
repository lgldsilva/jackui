package main

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/lgldsilva/jackui/internal/publicationprogress"
)

// progressFlushEvery is how often a node writes the progress of the uploads
// it runs; progressReadEvery how long a node reuses the others' it last read.
const (
	progressFlushEvery = 5 * time.Second
	progressReadEvery  = 3 * time.Second
	progressDBTimeout  = 2 * time.Second
)

// progressShare is the store sharedProgress writes to and reads from
// (publicationprogress.Store).
type progressShare interface {
	Replace(ctx context.Context, nodeID string, snaps []publicationprogress.Snapshot) error
	Fresh(ctx context.Context) (map[string]publicationprogress.Snapshot, error)
}

// sharedProgress answers the user routes with the live progress of an
// upload whichever node runs it: this node's own counters first, then what
// the other nodes reported (publication_progress, ignored once stale). It
// also computes this node's upload speeds and reports them with the bytes.
type sharedProgress struct {
	local  *publicationProgress
	share  progressShare
	nodeID string
	now    func() time.Time

	mu       sync.Mutex
	rates    map[string]int64
	last     map[string]rateSample
	remote   map[string]publicationprogress.Snapshot
	readAt   time.Time
	readOK   time.Time
	readFail bool
}

type rateSample struct {
	bytes int64
	at    time.Time
}

func newSharedProgress(local *publicationProgress, share progressShare, nodeID string) *sharedProgress {
	return &sharedProgress{local: local, share: share, nodeID: nodeID, now: time.Now,
		rates: map[string]int64{}, last: map[string]rateSample{}}
}

// BytesRead implements handlers.PublicationProgress.
func (p *sharedProgress) BytesRead(intentID string) (int64, bool) {
	if n, ok := p.local.BytesRead(intentID); ok {
		return n, true
	}
	sn, ok := p.remoteSnapshot(intentID)
	return sn.Bytes, ok
}

// RateBps implements handlers.PublicationRates: bytes per second.
func (p *sharedProgress) RateBps(intentID string) (int64, bool) {
	if _, ok := p.local.BytesRead(intentID); ok {
		p.mu.Lock()
		defer p.mu.Unlock()
		r, ok := p.rates[intentID]
		return r, ok
	}
	sn, ok := p.remoteSnapshot(intentID)
	return sn.RateBps, ok
}

// remoteSnapshot is another node's last report for intentID. The store is
// re-read at most every progressReadEvery (a failed read waits as long), and
// never under p.mu: one slow query must not stall every request and flush.
func (p *sharedProgress) remoteSnapshot(intentID string) (publicationprogress.Snapshot, bool) {
	p.mu.Lock()
	due := p.now().Sub(p.readAt) >= progressReadEvery
	if due {
		p.readAt = p.now()
	}
	p.mu.Unlock()
	if due {
		p.refreshRemote()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	sn, ok := p.remote[intentID]
	if !ok || sn.NodeID == p.nodeID {
		// This node's own row of an upload it no longer runs is not news.
		return publicationprogress.Snapshot{}, false
	}
	return sn, true
}

// refreshRemote reads the other nodes' fresh reports; a failure keeps the
// last answer (logged once until a read works again).
func (p *sharedProgress) refreshRemote() {
	ctx, cancel := context.WithTimeout(context.Background(), progressDBTimeout)
	fresh, err := p.share.Fresh(ctx)
	cancel()
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		if !p.readFail {
			slog.Warn("publication: reading shared progress failed", "err", err)
		}
		p.readFail = true
		// Past StaleAfter without a good read the last answer would show a
		// remote upload frozen: report nothing instead.
		if p.now().Sub(p.readOK) > publicationprogress.StaleAfter {
			p.remote = nil
		}
		return
	}
	p.remote, p.readFail, p.readOK = fresh, false, p.now()
}

// snapshots reads this node's counters and updates their speeds.
func (p *sharedProgress) snapshots() []publicationprogress.Snapshot {
	counts := p.local.all()
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]publicationprogress.Snapshot, 0, len(counts))
	for id, n := range counts {
		if prev, ok := p.last[id]; ok && now.After(prev.at) {
			p.rates[id] = int64(float64(max(n-prev.bytes, 0)) / now.Sub(prev.at).Seconds())
		}
		p.last[id] = rateSample{bytes: n, at: now}
		out = append(out, publicationprogress.Snapshot{IntentID: id, NodeID: p.nodeID, Bytes: n, RateBps: p.rates[id]})
	}
	for id := range p.last {
		if _, ok := counts[id]; !ok {
			delete(p.last, id)
			delete(p.rates, id)
		}
	}
	return out
}

// flush writes this node's progress (and removes its finished uploads).
func (p *sharedProgress) flush(ctx context.Context) error {
	wctx, cancel := context.WithTimeout(ctx, progressDBTimeout)
	defer cancel()
	return p.share.Replace(wctx, p.nodeID, p.snapshots())
}

// run flushes every `every` until ctx ends, then clears the node's rows.
func (p *sharedProgress) run(ctx context.Context, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	failing := false
	for {
		select {
		case <-ctx.Done():
			// Fresh context: ctx is already done, and the rows must go.
			clear, cancel := context.WithTimeout(context.Background(), progressDBTimeout)
			_ = p.share.Replace(clear, p.nodeID, nil)
			cancel()
			return
		case <-tick.C:
			err := p.flush(ctx)
			if err != nil && !failing && ctx.Err() == nil {
				slog.Warn("publication: sharing upload progress failed", "err", err)
			}
			failing = err != nil
		}
	}
}
