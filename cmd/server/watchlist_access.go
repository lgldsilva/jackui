package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/lgldsilva/jackui/internal/watchlist"
)

var errAutoDownloadRefused = errors.New("the access policy does not let this account queue downloads")

// policyEnqueuer asks the access policy before a watchlist queues a download
// for its owner. Nothing else stands between a saved watchlist and the
// downloads table, and a row there is what lets its owner play the torrent.
type policyEnqueuer struct {
	next    watchlist.Enqueuer
	allowed func(ctx context.Context, userID int) (bool, error)
}

// NOSONAR: the parameter list is the watchlist.Enqueuer contract.
func (p policyEnqueuer) EnqueueMagnet(ctx context.Context, userID int, infoHash, name, magnet, tracker string) (bool, error) {
	ok, err := p.allowed(ctx, userID)
	if err != nil {
		return false, fmt.Errorf("access policy unavailable: %w", err)
	}
	if !ok {
		return false, errAutoDownloadRefused
	}
	return p.next.EnqueueMagnet(ctx, userID, infoHash, name, magnet, tracker)
}

// watchlistEnqueuer is the downloads queue as the watchlist worker reaches it;
// nil when there is no queue.
func watchlistEnqueuer(deps *appDeps) watchlist.Enqueuer {
	if deps.downloadsStore == nil {
		return nil
	}
	if deps.access == nil {
		return deps.downloadsStore
	}
	return policyEnqueuer{next: deps.downloadsStore, allowed: deps.access.AutoDownloadAllowed}
}
