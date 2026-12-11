package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/lgldsilva/jackui/internal/handlers"
	"github.com/lgldsilva/jackui/internal/publicationbatch"
	"github.com/lgldsilva/jackui/internal/publicationdrive"
	"github.com/lgldsilva/jackui/internal/publicationnodes"
	"github.com/lgldsilva/jackui/internal/publicationrequest"
	"github.com/lgldsilva/jackui/internal/publicationworker"
)

// publicationThrottleWrite bounds the write that shows a node's Drive
// throttle to the other nodes.
const publicationThrottleWrite = 5 * time.Second

// publicationBatches is the batch routes' dependency: nil Runner (routes not
// mounted) where direct publication is off.
func publicationBatches(svc *publicationrequest.Service, runner *publicationbatch.Runner) handlers.PublicationBatches {
	if svc == nil || runner == nil {
		return handlers.PublicationBatches{}
	}
	return handlers.PublicationBatches{Runner: runner,
		Validate: func(ctx context.Context, user int64, r publicationrequest.DirectBatchRequest) (handlers.PreparedBatch, error) {
			b, err := svc.PrepareDirectBatch(ctx, user, r)
			if err != nil {
				return nil, err // never a typed nil inside the interface
			}
			return b, nil
		}}
}

// driveThrottle tells the worker which Execute errors are Drive asking the
// node to come back later.
func driveThrottle(err error) (publicationworker.Throttle, bool) {
	th, ok := publicationdrive.ThrottleOf(err)
	if !ok {
		return publicationworker.Throttle{}, false
	}
	return publicationworker.Throttle{Reason: th.Reason, Long: th.Kind == publicationdrive.ThrottleQuota, RetryAfter: th.RetryAfter}, true
}

// recordThrottle shares the node's per-account pauses with every node (the
// owner's pack cards show them); nil when there is no shared node store. An
// empty account clears every pause of the node (a worker starting afresh).
func recordThrottle(nodes *publicationnodes.Store, nodeID string) func(string, time.Time, string) {
	if nodes == nil {
		return nil
	}
	return func(account string, until time.Time, reason string) {
		ctx, cancel := context.WithTimeout(context.Background(), publicationThrottleWrite)
		defer cancel()
		var err error
		if account == "" {
			err = nodes.ClearThrottles(ctx, nodeID)
		} else {
			err = nodes.SetThrottle(ctx, nodeID, account, until, reason)
		}
		if err != nil {
			slog.Warn("publication: could not record a Drive throttle", "node", nodeID, "err", err)
		}
	}
}
