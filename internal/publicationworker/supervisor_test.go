package publicationworker

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/nodelease"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// idleExecutor executes nothing; it only reports the lease it was built for.
type idleExecutor struct{ lease nodelease.Lease }

func (e idleExecutor) Execute(context.Context, int64, string, string) (publicationintent.Intent, error) {
	return publicationintent.Intent{}, errors.New("nothing to run")
}
func (e idleExecutor) NodeLease() nodelease.Lease { return e.lease }

type noIntents struct{}

func (noIntents) ClaimableForNodeExcept(context.Context, string, int, []string, []string) ([]publicationintent.Candidate, error) {
	return nil, nil
}

// builds records every lease the supervisor built an Executor for.
type builds struct {
	mu     sync.Mutex
	leases []nodelease.Lease
	err    error
}

func (b *builds) build(l nodelease.Lease) (Executor, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.err != nil {
		return nil, b.err
	}
	b.leases = append(b.leases, l)
	return idleExecutor{lease: l}, nil
}

func (b *builds) snapshot() []nodelease.Lease {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]nodelease.Lease(nil), b.leases...)
}

func supervisorConfig(nodes *nodelease.Store, b *builds) SupervisorConfig {
	return SupervisorConfig{NodeID: "node-sup", NodeTTL: 2 * time.Second, Nodes: nodes, NewExecutor: b.build,
		Worker: Config{Intents: noIntents{}, WorkerID: "worker-sup", Poll: 20 * time.Millisecond}, RetryWait: 50 * time.Millisecond}
}

func superviseInBackground(cfg SupervisorConfig) (cancel func() error) {
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Supervise(ctx, cfg) }()
	return func() error { stop(); return <-done }
}

// The supervisor holds the node while it runs, builds the Executor for the
// lease it holds, and releases the node when it stops.
func TestSuperviseHoldsTheNodeAndReleasesItOnStop(t *testing.T) {
	nodes, err := nodelease.New(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	b := &builds{}
	stop := superviseInBackground(supervisorConfig(nodes, b))
	eventually(t, "executor built", func() bool { return len(b.snapshot()) == 1 })
	if _, err := nodes.Acquire(context.Background(), "node-sup", 2*time.Second); !errors.Is(err, nodelease.ErrNodeBusy) {
		t.Fatalf("acquire while supervised: %v, want ErrNodeBusy", err)
	}
	if err := stop(); err != nil {
		t.Fatalf("Supervise after cancel: %v", err)
	}
	if _, err := nodes.Acquire(context.Background(), "node-sup", 2*time.Second); err != nil {
		t.Fatalf("the node was not released: %v", err)
	}
}

// A node held by another instance is waited for; a node lost mid-run is
// re-acquired, and the new lease gets a NEW Executor.
func TestSuperviseWaitsForABusyNodeAndReacquiresALostOne(t *testing.T) {
	nodes, err := nodelease.New(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	other, err := nodes.Acquire(ctx, "node-sup", 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	b := &builds{}
	stop := superviseInBackground(supervisorConfig(nodes, b))
	time.Sleep(200 * time.Millisecond)
	if n := len(b.snapshot()); n != 0 {
		t.Fatalf("built %d executors while another instance held the node", n)
	}
	if err := nodes.Release(ctx, other); err != nil {
		t.Fatal(err)
	}
	eventually(t, "first lease", func() bool { return len(b.snapshot()) == 1 })

	// Take the node away: release the supervisor's lease as an operator would
	// after a partition, then let it go again.
	first := b.snapshot()[0]
	if err := nodes.Release(ctx, first); err != nil {
		t.Fatal(err)
	}
	eventually(t, "re-acquired", func() bool { return len(b.snapshot()) == 2 })
	second := b.snapshot()[1]
	if second.InstanceID == first.InstanceID || second.Epoch <= first.Epoch {
		t.Fatalf("second lease %+v does not supersede %+v", second, first)
	}
	if err := stop(); err != nil {
		t.Fatalf("Supervise after cancel: %v", err)
	}
}

// A configuration error stops the supervisor instead of looping.
func TestSuperviseStopsOnAConfigurationError(t *testing.T) {
	nodes, err := nodelease.New(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	b := &builds{err: errors.New("no drive credentials")}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := Supervise(ctx, supervisorConfig(nodes, b)); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Supervise with a failing executor factory: %v, want its error", err)
	}
	// The node it acquired was released on the way out.
	if _, err := nodes.Acquire(context.Background(), "node-sup", 2*time.Second); err != nil {
		t.Fatalf("node left held: %v", err)
	}
	for name, mutate := range map[string]func(*SupervisorConfig){
		"bad node id":    func(c *SupervisorConfig) { c.NodeID = "Node X" },
		"no nodes":       func(c *SupervisorConfig) { c.Nodes = nil },
		"no factory":     func(c *SupervisorConfig) { c.NewExecutor = nil },
		"short ttl":      func(c *SupervisorConfig) { c.NodeTTL = time.Millisecond },
		"negative retry": func(c *SupervisorConfig) { c.RetryWait = -time.Second },
	} {
		cfg := supervisorConfig(nodes, &builds{})
		mutate(&cfg)
		if err := Supervise(context.Background(), cfg); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: %v, want ErrInvalid", name, err)
		}
	}
}

// flakyRenewals fails the first Renew after each Acquire: a database blip
// the worker reads as a lost node while the lease row is still live.
type flakyRenewals struct {
	*nodelease.Store
	mu     sync.Mutex
	failed map[string]bool
}

func (f *flakyRenewals) Renew(ctx context.Context, l nodelease.Lease, ttl time.Duration) (nodelease.Lease, error) {
	f.mu.Lock()
	first := !f.failed[l.InstanceID]
	f.failed[l.InstanceID] = true
	f.mu.Unlock()
	if first {
		return nodelease.Lease{}, errors.New("database blip")
	}
	return f.Store.Renew(ctx, l, ttl)
}

// A lease the worker gave up on after a transient renewal failure is
// released at once, so the supervisor re-acquires the node without waiting
// for the old lease to expire.
func TestSuperviseReleasesALeaseItGaveUpOn(t *testing.T) {
	nodes, err := nodelease.New(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	b := &builds{}
	cfg := supervisorConfig(nodes, b)
	cfg.NodeTTL = time.Minute // the old lease would hold the node for a minute
	cfg.Nodes = &flakyRenewals{Store: nodes, failed: map[string]bool{}}
	stop := superviseInBackground(cfg)
	deadline := time.Now().Add(5 * time.Second)
	for len(b.snapshot()) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("built %d executors in 5s, want the node re-acquired well before the TTL", len(b.snapshot()))
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}
