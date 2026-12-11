package publicationworker

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/nodelease"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

var lease = nodelease.Lease{NodeID: "node-w", InstanceID: "instance-w", Epoch: 3}

type call struct {
	owner int64
	id    string
}

// fakes records what the worker did and answers from scripts.
type fakes struct {
	mu      sync.Mutex
	listed  []publicationintent.Candidate
	listErr error
	lists   int
	calls   []call
	results map[string]error // per intent id
	vanish  map[string]bool  // leaves the listing once executed (finished)
	// ignoreExclude lists intents even when excluded: a listing past the
	// exclude cap (MaxExcluded).
	ignoreExclude bool
	exclude       [][]string // every exclude list the worker sent
	times         map[string][]time.Time
	renewAt       []time.Time
	states        map[string]publicationintent.State
	block         map[string]bool // Execute waits for its ctx
	ctxErrs       []error         // the cause seen by blocked Executes
	renew         func(n int) error
	renews        int
	// hangFrom makes the n-th and later renewals wait for their context.
	hangFrom int
	leases   []nodelease.Lease
	nodes    []string
	// execNode, when set, is the node lease the Executor reports instead of
	// the worker's own.
	execNode *nodelease.Lease
}

func (f *fakes) NodeLease() nodelease.Lease {
	if f.execNode != nil {
		return *f.execNode
	}
	return lease
}

func (f *fakes) ClaimableForNodeExcept(_ context.Context, node string, limit int, exclude, accounts []string) ([]publicationintent.Candidate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists++
	f.nodes = append(f.nodes, node)
	if f.listErr != nil {
		return nil, f.listErr
	}
	f.exclude = append(f.exclude, append([]string(nil), exclude...))
	skip := map[string]bool{}
	for _, id := range exclude {
		skip[id] = true
	}
	skipAccount := map[string]bool{}
	for _, a := range accounts {
		skipAccount[a] = true
	}
	var out []publicationintent.Candidate
	for _, c := range f.listed {
		if (f.ignoreExclude || !skip[c.IntentID]) && !skipAccount[c.AccountID] && len(out) < limit {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f *fakes) Execute(ctx context.Context, owner int64, id, worker string) (publicationintent.Intent, error) {
	f.mu.Lock()
	f.calls = append(f.calls, call{owner, id})
	if f.times == nil {
		f.times = map[string][]time.Time{}
	}
	f.times[id] = append(f.times[id], time.Now())
	if f.vanish[id] {
		kept := f.listed[:0:0]
		for _, c := range f.listed {
			if c.IntentID != id {
				kept = append(kept, c)
			}
		}
		f.listed = kept
	}
	block, err := f.block[id], f.results[id]
	f.mu.Unlock()
	if worker != "worker-w" {
		return publicationintent.Intent{}, errors.New("wrong worker id")
	}
	if block {
		<-ctx.Done()
		f.mu.Lock()
		f.ctxErrs = append(f.ctxErrs, context.Cause(ctx))
		f.mu.Unlock()
		return publicationintent.Intent{}, ctx.Err()
	}
	f.mu.Lock()
	state, ok := f.states[id]
	f.mu.Unlock()
	if !ok { // Execute's real shapes: done, or left resumable with its cause
		state = publicationintent.RemoteVerified
		if err != nil {
			state = publicationintent.Staged
		}
	}
	return publicationintent.Intent{ID: id, State: state}, err
}

func (f *fakes) Renew(ctx context.Context, l nodelease.Lease, ttl time.Duration) (nodelease.Lease, error) {
	f.mu.Lock()
	f.renews++
	n := f.renews
	f.leases = append(f.leases, l)
	f.renewAt = append(f.renewAt, time.Now())
	fn, hang := f.renew, f.hangFrom > 0 && n >= f.hangFrom
	f.mu.Unlock()
	if hang {
		<-ctx.Done()
		return nodelease.Lease{}, ctx.Err()
	}
	if fn != nil {
		if err := fn(n); err != nil {
			return nodelease.Lease{}, err
		}
	}
	l.ExpiresAt = time.Now().Add(ttl)
	return l, nil
}

func (f *fakes) snapshot() (calls []call, renews, lists int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]call(nil), f.calls...), f.renews, f.lists
}

func (f *fakes) config() Config {
	return Config{Node: lease, NodeTTL: 3 * time.Second, Leases: f, Intents: f, Executor: f, WorkerID: "worker-w",
		Poll: 20 * time.Millisecond, RetryBase: time.Hour, RetryMax: time.Hour}
}

// runFor runs the worker until cond holds (or 5s pass) and returns its error.
func runFor(t *testing.T, cfg Config, cond func() bool) error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg) }()
	deadline := time.After(5 * time.Second)
	for !cond() {
		select {
		case err := <-done:
			return err
		case <-deadline:
			cancel()
			<-done
			t.Fatal("condition not reached within 5s")
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after its context ended")
		return nil
	}
}

// logSink collects the worker's log lines.
type logSink struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logSink) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logSink) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (l *logSink) logger() *slog.Logger { return slog.New(slog.NewTextHandler(l, nil)) }

func (f *fakes) count(id string) int {
	c, _, _ := f.snapshot()
	n := 0
	for _, x := range c {
		if x.id == id {
			n++
		}
	}
	return n
}
