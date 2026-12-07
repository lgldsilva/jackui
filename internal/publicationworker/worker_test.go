package publicationworker

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/nodelease"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

func TestBackoffDoublesUpToItsCap(t *testing.T) {
	cfg := Config{RetryBase: time.Second, RetryMax: 5 * time.Second}
	var got []time.Duration
	for n := 1; n <= 5; n++ {
		got = append(got, backoff(cfg, n))
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 5 * time.Second, 5 * time.Second}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("backoff=%v, want %v", got, want)
		}
	}
	if backoff(cfg, 200) != 5*time.Second {
		t.Fatal("a large failure count must not overflow past the cap")
	}
}

func TestRunValidatesTheConfig(t *testing.T) {
	f := &fakes{}
	for name, mutate := range map[string]func(*Config){
		"invalid lease":  func(c *Config) { c.Node = nodelease.Lease{} },
		"short ttl":      func(c *Config) { c.NodeTTL = 500 * time.Millisecond },
		"long ttl":       func(c *Config) { c.NodeTTL = nodelease.MaxTTL + time.Second },
		"no leases":      func(c *Config) { c.Leases = nil },
		"no intents":     func(c *Config) { c.Intents = nil },
		"no executor":    func(c *Config) { c.Executor = nil },
		"no worker id":   func(c *Config) { c.WorkerID = " " },
		"negative batch": func(c *Config) { c.Batch = -1 },
		"big batch":      func(c *Config) { c.Batch = publicationintent.MaxCandidates + 1 },
		"max below base": func(c *Config) { c.RetryBase, c.RetryMax = time.Minute, time.Second },
	} {
		cfg := f.config()
		mutate(&cfg)
		if err := Run(context.Background(), cfg); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: err=%v, want ErrInvalid", name, err)
		}
	}
	//nolint:staticcheck // a nil context is the invalid argument under test
	if err := Run(nil, f.config()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil ctx err=%v, want ErrInvalid", err)
	}
	if _, renews, lists := f.snapshot(); renews != 0 || lists != 0 {
		t.Fatalf("an invalid config renewed %d / listed %d times", renews, lists)
	}
}

// An Executor built with another instance (or epoch) of the node would have
// every Claim fenced: Run refuses it as a configuration error before
// renewing or listing anything, instead of reporting a lost node.
func TestRunRefusesAnExecutorOfAnotherInstanceOfTheNode(t *testing.T) {
	for name, other := range map[string]nodelease.Lease{
		"other node":     {NodeID: "node-x", InstanceID: lease.InstanceID, Epoch: lease.Epoch},
		"other instance": {NodeID: lease.NodeID, InstanceID: "instance-x", Epoch: lease.Epoch},
		"other epoch":    {NodeID: lease.NodeID, InstanceID: lease.InstanceID, Epoch: lease.Epoch + 1},
	} {
		f := &fakes{execNode: &other}
		if err := Run(context.Background(), f.config()); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: err=%v, want ErrInvalid", name, err)
		}
		if _, renews, lists := f.snapshot(); renews != 0 || lists != 0 {
			t.Fatalf("%s: renewed %d / listed %d times", name, renews, lists)
		}
	}
	// Only the identity is compared: the expiry the Executor saw is older
	// than any renewal's.
	same := lease
	same.ExpiresAt = time.Now().Add(-time.Hour)
	f := &fakes{execNode: &same, listed: []publicationintent.Candidate{{IntentID: "a", OwnerID: 1}}}
	if err := runFor(t, f.config(), func() bool { return f.count("a") >= 1 }); err != nil {
		t.Fatalf("same identity, older expiry: err=%v", err)
	}
}
