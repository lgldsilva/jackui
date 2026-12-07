package publicationworker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/lgldsilva/jackui/internal/nodelease"
)

// NodeStore acquires, renews and releases node leases (nodelease.Store).
type NodeStore interface {
	Acquire(ctx context.Context, nodeID string, ttl time.Duration) (nodelease.Lease, error)
	Renew(ctx context.Context, l nodelease.Lease, ttl time.Duration) (nodelease.Lease, error)
	Release(ctx context.Context, l nodelease.Lease) error
}

// SupervisorConfig configures Supervise. NodeID, NodeTTL, Nodes and
// NewExecutor are required; Worker carries the rest of the worker's Config
// (Intents and WorkerID are required there; Node, NodeTTL, Leases and
// Executor are filled in per lease).
type SupervisorConfig struct {
	NodeID  string
	NodeTTL time.Duration
	Nodes   NodeStore
	// NewExecutor builds the Executor for one lease: every lease gets its
	// own, so the Executor always claims with the instance the worker holds.
	NewExecutor func(nodelease.Lease) (Executor, error)
	Worker      Config
	// RetryWait is the pause before acquiring again after the node was
	// busy, lost or unreachable. Default 5s.
	RetryWait time.Duration
}

const releaseTimeout = 5 * time.Second

// Supervise owns the node lease for Run: it acquires the node (waiting
// while another live instance holds it), builds an Executor for that lease,
// runs the worker, and acquires again after the lease is lost. It returns
// nil once ctx ends, after releasing the lease it held, and an error when
// the configuration proves wrong (an Executor that cannot be built, or Run
// reporting ErrInvalid), also after releasing.
func Supervise(ctx context.Context, cfg SupervisorConfig) error {
	if ctx == nil || !nodelease.ValidNodeID(cfg.NodeID) || cfg.Nodes == nil || cfg.NewExecutor == nil ||
		cfg.NodeTTL < nodelease.MinTTL || cfg.NodeTTL > nodelease.MaxTTL || cfg.RetryWait < 0 {
		return ErrInvalid
	}
	if cfg.RetryWait == 0 {
		cfg.RetryWait = 5 * time.Second
	}
	logger := cfg.Worker.Logger
	if logger == nil {
		logger = slog.Default()
	}
	for ctx.Err() == nil {
		lease, err := cfg.Nodes.Acquire(ctx, cfg.NodeID, cfg.NodeTTL)
		if err != nil {
			if !errors.Is(err, nodelease.ErrNodeBusy) && ctx.Err() == nil {
				logger.Warn("publication supervisor: acquiring the node failed", "node", cfg.NodeID, "err", err)
			}
			wait(ctx, cfg.RetryWait)
			continue
		}
		// The lease is released on every way out, ErrNodeLost included: the
		// worker also gives up on a lease it could not CONFIRM (a renewal
		// that failed or hung), whose row may still be live and would hold
		// the node until it expires. Release is fenced on the instance and
		// epoch, so a lease really taken over is left alone.
		err = runLeaseReleasing(ctx, cfg, lease, logger)
		switch {
		case errors.Is(err, ErrNodeLost):
			logger.Warn("publication supervisor: node lease lost; acquiring again", "node", cfg.NodeID)
			wait(ctx, cfg.RetryWait)
		case err != nil:
			return err
		default:
			return nil
		}
	}
	return nil
}

// runLeaseReleasing runs lease and releases it afterwards, even on a panic.
func runLeaseReleasing(ctx context.Context, cfg SupervisorConfig, lease nodelease.Lease, logger *slog.Logger) error {
	defer release(ctx, cfg.Nodes, lease, logger)
	return runLease(ctx, cfg, lease)
}

// runLease builds the Executor for lease and runs the worker on it.
func runLease(ctx context.Context, cfg SupervisorConfig, lease nodelease.Lease) error {
	exec, err := cfg.NewExecutor(lease)
	if err != nil {
		return fmt.Errorf("%w: building the executor: %w", ErrInvalid, err)
	}
	w := cfg.Worker
	w.Node, w.NodeTTL, w.Leases, w.Executor = lease, cfg.NodeTTL, cfg.Nodes, exec
	return Run(ctx, w)
}

// release gives the node back on a context that outlives ctx; a lease that
// is already lost has nothing to give back.
func release(ctx context.Context, nodes NodeStore, lease nodelease.Lease, logger *slog.Logger) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
	defer cancel()
	if err := nodes.Release(rctx, lease); err != nil && !errors.Is(err, nodelease.ErrLeaseLost) {
		logger.Warn("publication supervisor: releasing the node failed", "node", lease.NodeID, "err", err)
	}
}

func wait(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
