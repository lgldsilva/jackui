// Package publicationworker runs one node's publication intents: it lists
// the intents whose source is this node and that a Claim would accept, and
// calls Executor.Execute for each, for its owner, one at a time, while it
// keeps the node's lease alive.
//
// EXPERIMENTAL and not wired: nothing in the server calls Run.
//
// What it proves (unit tests with fakes; the listing itself against real
// PostgreSQL, held to what Claim accepts): each claimable intent is executed
// for the owner the journal names; the lease is confirmed before any work
// and renewed every NodeTTL/3; the worker stops — cancelling the Execute in
// flight — as soon as the lease is lost (a refused renewal, an Execute
// fenced on the node, or no renewal confirmed before the LOCAL deadline:
// start of the last confirmed renewal + NodeTTL, a hanging renewal
// included), returning ErrNodeLost; an Executor bound to another node, or
// a TTL the lease store refuses at start, stops it with ErrInvalid (an
// Executor holding another instance or epoch of the node is refused before
// anything runs); an
// intent another worker holds is skipped; a terminal outcome —
// (RemoteVerified|Failed, with or without an error) — is finished; an
// intent whose owner the Authorizer definitively refused
// (publicationintent.ErrAuthorizationRefused, e.g. no Drive grant) is logged
// as a refusal and waits RetryMax at once, never terminal; any
// other failing or unfinished
// intent is retried after a per-intent exponential backoff, excluded from
// the listing meanwhile so it never hides newer intents; a pass that
// finishes nothing waits Poll.
//
// End to end (real PostgreSQL, the real nodelease and publicationintent
// stores and Executor; an in-memory provider and a file stager): every
// intent of the node is published and verified exactly once, another node's
// is untouched, and a takeover mid-upload stops the worker with ErrNodeLost
// while the new holder's worker finishes the intent.
//
// What it does NOT prove: anything the Executor does beyond that (each
// operation is fenced in the database on the node lease, which is what keeps
// a stale worker's writes out — stopping early only saves effort); a real
// provider, stager or the streaming/observed paths; how promptly it
// stops beyond the Executor's own honouring of its context (Run waits for
// the Execute in flight, with no time limit of its own, and Execute's
// cleanup may add a few seconds); a local clock that runs at the database's
// rate (the local deadline assumes it); concurrency (intents run
// sequentially); fairness beyond oldest-first; that the owner is still
// allowed to publish (the Executor's Authorizer re-checks it); or that the
// Execute errors it logs carry no secrets (they are logged as returned). An
// intent whose lease another worker of the node keeps winning is skipped
// without backoff. Run never acquires or releases the node lease: its caller
// owns it. Supervise is that caller: it acquires the node (waiting while
// another instance holds it), builds an Executor per lease, runs the worker,
// acquires again after a loss and releases the node when it stops.
package publicationworker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/lgldsilva/jackui/internal/nodelease"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

var (
	// ErrInvalid: an invalid configuration.
	ErrInvalid = errors.New("publicationworker: invalid configuration")
	// ErrNodeLost: the node lease was lost, or could not be confirmed before
	// it would expire; the worker stopped.
	ErrNodeLost = fmt.Errorf("publicationworker: node lease lost: %w", nodelease.ErrLeaseLost)
)

// Executor runs one intent (publicationintent.Executor). NodeLease is the
// node lease it claims and fences with: it must be the same instance and
// epoch as Config.Node.
type Executor interface {
	Execute(ctx context.Context, principalID int64, intentID, workerID string) (publicationintent.Intent, error)
	NodeLease() nodelease.Lease
}

// Intents lists a node's claimable intents (publicationintent.Store).
type Intents interface {
	ClaimableForNodeExcept(ctx context.Context, nodeID string, limit int, exclude, accounts []string) ([]publicationintent.Candidate, error)
}

// NodeLeases renews the node lease (nodelease.Store).
type NodeLeases interface {
	Renew(ctx context.Context, l nodelease.Lease, ttl time.Duration) (nodelease.Lease, error)
}

// Config configures Run. Node, NodeTTL, Leases, Intents, Executor and
// WorkerID are required; the rest have defaults.
type Config struct {
	// Node is the live node lease the Executor was built with.
	Node nodelease.Lease
	// NodeTTL is the TTL each renewal asks for; renewals run every NodeTTL/3.
	NodeTTL  time.Duration
	Leases   NodeLeases
	Intents  Intents
	Executor Executor
	WorkerID string
	// Poll is the wait when there is nothing to run. Default 30s.
	Poll time.Duration
	// Batch is how many candidates one listing asks for. Default 10.
	Batch int
	// RetryBase and RetryMax bound the per-intent backoff after a failed
	// Execute. Defaults 30s and 30m.
	RetryBase, RetryMax time.Duration
	// Throttled tells an Execute error that is the provider asking to come
	// back later (nil: none is): the worker then pauses that intent's
	// account (see Throttle) instead of backing off that one intent.
	Throttled func(error) (Throttle, bool)
	// ThrottleBase, ThrottleQuotaBase and ThrottleMax bound the pause;
	// defaults 1m, 15m and 1h.
	ThrottleBase, ThrottleQuotaBase, ThrottleMax time.Duration
	// OnThrottle, when set, is told when an account's pause starts
	// (account, until, reason) and when its uploads flow again (account,
	// zero time, ""); an empty account with a zero time, when the worker
	// starts, clears every pause of the node.
	OnThrottle func(account string, until time.Time, reason string)
	Logger     *slog.Logger
}

// Run works until ctx ends (nil), the node lease is lost (ErrNodeLost) or
// the configuration proves wrong (ErrInvalid: the lease store refuses the
// renewal as invalid, or the Executor serves another node). The lease is
// renewed once before anything else: a lease Run cannot confirm is treated
// as lost.
func Run(ctx context.Context, cfg Config) error {
	if ctx == nil {
		return ErrInvalid
	}
	cfg, err := withDefaults(cfg)
	if err != nil {
		return err
	}
	ka, err := confirm(ctx, cfg)
	if err != nil || ka == nil {
		return err
	}
	runCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	renewing := make(chan struct{})
	go func() { defer close(renewing); ka.run(runCtx, stop) }()
	w := &worker{cfg: cfg, ctx: runCtx, stop: stop, retry: map[string]retry{}}
	w.loop()
	stop(nil)
	<-renewing
	if cause := context.Cause(runCtx); errors.Is(cause, ErrNodeLost) || errors.Is(cause, ErrInvalid) {
		return cause
	}
	return nil
}

func withDefaults(cfg Config) (Config, error) {
	if !cfg.Node.Valid() || cfg.NodeTTL < nodelease.MinTTL || cfg.NodeTTL > nodelease.MaxTTL || cfg.Leases == nil || cfg.Intents == nil || cfg.Executor == nil ||
		strings.TrimSpace(cfg.WorkerID) == "" || cfg.Batch < 0 || cfg.Batch > publicationintent.MaxCandidates ||
		cfg.Poll < 0 || cfg.RetryBase < 0 || cfg.RetryMax < 0 || cfg.ThrottleBase < 0 || cfg.ThrottleQuotaBase < 0 || cfg.ThrottleMax < 0 {
		return cfg, ErrInvalid
	}
	if n := cfg.Executor.NodeLease(); n.NodeID != cfg.Node.NodeID || n.InstanceID != cfg.Node.InstanceID || n.Epoch != cfg.Node.Epoch {
		return cfg, fmt.Errorf("%w: the executor's node lease is not this worker's", ErrInvalid)
	}
	if cfg.Poll == 0 {
		cfg.Poll = 30 * time.Second
	}
	if cfg.Batch == 0 {
		cfg.Batch = 10
	}
	if cfg.RetryBase == 0 {
		cfg.RetryBase = 30 * time.Second
	}
	if cfg.RetryMax == 0 {
		cfg.RetryMax = 30 * time.Minute
	}
	if cfg.RetryMax < cfg.RetryBase {
		return cfg, ErrInvalid
	}
	if cfg.ThrottleBase == 0 {
		cfg.ThrottleBase = defaultThrottleBase
	}
	if cfg.ThrottleQuotaBase == 0 {
		cfg.ThrottleQuotaBase = defaultThrottleQuotaBase
	}
	if cfg.ThrottleMax == 0 {
		cfg.ThrottleMax = defaultThrottleMax
	}
	if cfg.ThrottleMax < cfg.ThrottleBase || cfg.ThrottleMax < cfg.ThrottleQuotaBase {
		return cfg, ErrInvalid
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return cfg, nil
}

// backoff is the wait after the n-th consecutive failure of one intent:
// RetryBase doubled n-1 times, capped at RetryMax.
func backoff(cfg Config, failures int) time.Duration {
	d := cfg.RetryBase
	for i := 1; i < failures && d < cfg.RetryMax; i++ {
		d *= 2
	}
	return min(d, cfg.RetryMax)
}
