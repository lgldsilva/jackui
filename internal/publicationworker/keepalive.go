package publicationworker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/lgldsilva/jackui/internal/nodelease"
)

// keepAlive renews the node lease and knows the LOCAL deadline past which
// the lease can no longer be assumed live: the start of the last confirmed
// renewal + NodeTTL (the database clock is never compared with ours).
//
// The renewal always names cfg.Node: Renew keeps the instance and epoch, and
// the expiry it returns is on the database clock, which is never used here.
type keepAlive struct {
	cfg      Config
	deadline time.Time
}

// confirm renews once, synchronously: Run works only under a lease it has
// just confirmed. A nil keepAlive with a nil error means ctx already ended.
func confirm(ctx context.Context, cfg Config) (*keepAlive, error) {
	ka := &keepAlive{cfg: cfg, deadline: time.Now().Add(cfg.NodeTTL)}
	err := ka.renew(ctx)
	switch {
	case err == nil:
		return ka, nil
	case errors.Is(err, nodelease.ErrLeaseLost):
	case ctx.Err() != nil:
		return nil, nil // stopped before starting: a clean stop
	case errors.Is(err, nodelease.ErrInvalid):
		return nil, fmt.Errorf("%w: the node lease store refused the renewal: %w", ErrInvalid, err)
	}
	cfg.Logger.Error("publication worker: node lease not confirmed", "node", cfg.Node.NodeID, "err", err)
	return nil, ErrNodeLost
}

// renew bounds the call by the deadline: a renewal that cannot answer before
// the lease would expire confirms nothing.
func (ka *keepAlive) renew(ctx context.Context) error {
	start := time.Now()
	rctx, cancel := context.WithDeadline(ctx, ka.deadline)
	defer cancel()
	if _, err := ka.cfg.Leases.Renew(rctx, ka.cfg.Node, ka.cfg.NodeTTL); err != nil {
		return err
	}
	ka.deadline = start.Add(ka.cfg.NodeTTL)
	return nil
}

// run renews every NodeTTL/3, retries a failed renewal sooner, and ends the
// worker (lost(ErrNodeLost)) on a refused renewal or once the deadline
// passes without a confirmed one.
func (ka *keepAlive) run(ctx context.Context, lost context.CancelCauseFunc) {
	wait := ka.cfg.NodeTTL / 3
	for {
		timer := time.NewTimer(min(wait, time.Until(ka.deadline)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if !time.Now().Before(ka.deadline) {
			ka.cfg.Logger.Error("publication worker: node lease renewal not confirmed in time; stopping", "node", ka.cfg.Node.NodeID)
			lost(ErrNodeLost)
			return
		}
		err := ka.renew(ctx)
		switch {
		case err == nil:
			wait = ka.cfg.NodeTTL / 3
		case errors.Is(err, nodelease.ErrLeaseLost):
			ka.cfg.Logger.Error("publication worker: node lease lost; stopping", "node", ka.cfg.Node.NodeID)
			lost(ErrNodeLost)
			return
		case ctx.Err() == nil:
			ka.cfg.Logger.Warn("publication worker: node lease renewal failed; retrying", "node", ka.cfg.Node.NodeID, "err", err)
			wait = ka.cfg.NodeTTL / 6
		}
	}
}
