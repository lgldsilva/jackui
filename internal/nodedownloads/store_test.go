package nodedownloads

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/nodelease"
)

type fixture struct {
	db    *sql.DB
	store *Store
	nodes *nodelease.Store
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	db := dbtest.NewIsolatedDB(t)
	store, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := nodelease.New(db)
	if err != nil {
		t.Fatal(err)
	}
	return fixture{db: db, store: store, nodes: nodes}
}

func (f fixture) acquire(t *testing.T, node string, ttl time.Duration) nodelease.Lease {
	t.Helper()
	l, err := f.nodes.Acquire(context.Background(), node, ttl)
	if err != nil {
		t.Fatalf("acquire %s: %v", node, err)
	}
	return l
}

// takeOver releases old and acquires the node again: a restarted instance.
func (f fixture) takeOver(t *testing.T, old nodelease.Lease) nodelease.Lease {
	t.Helper()
	if err := f.nodes.Release(context.Background(), old); err != nil {
		t.Fatal(err)
	}
	return f.acquire(t, old.NodeID, time.Minute)
}

func hashN(n int) string { return fmt.Sprintf("%040x", n) }

func (f fixture) enqueue(t *testing.T, node string, user int64, n int) Job {
	t.Helper()
	j, err := f.store.Enqueue(context.Background(), Job{NodeID: node, UserID: user, InfoHash: hashN(n), FileIndex: -2})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	return j
}

func (f fixture) get(t *testing.T, id int64) Job {
	t.Helper()
	var j Job
	err := f.db.QueryRowContext(context.Background(), `SELECT node_id, state, fencing_token, COALESCE(claim_instance,''), COALESCE(claim_epoch,0)
	 FROM node_downloads WHERE id=$1`, id).Scan(&j.NodeID, &j.State, &j.FencingToken, &j.ClaimInstance, &j.ClaimEpoch)
	if err != nil {
		t.Fatal(err)
	}
	j.ID = id
	return j
}

func TestEnqueueValidatesAndStartsQueuedUnclaimed(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	j := f.enqueue(t, "node-a", 7, 1)
	if j.ID <= 0 || j.State != Queued || j.NodeID != "node-a" || j.ClaimInstance != "" || j.ClaimEpoch != 0 || j.FencingToken != 0 {
		t.Fatalf("enqueued=%+v, want a queued, unclaimed job on node-a", j)
	}
	for name, bad := range map[string]Job{
		"bad node":       {NodeID: "Node A", UserID: 7, InfoHash: hashN(2), FileIndex: 0},
		"bad hash":       {NodeID: "node-a", UserID: 7, InfoHash: "xyz", FileIndex: 0},
		"upper hash":     {NodeID: "node-a", UserID: 7, InfoHash: strings.ToUpper(hashN(0xabc)), FileIndex: 0},
		"bad file index": {NodeID: "node-a", UserID: 7, InfoHash: hashN(2), FileIndex: -3},
		"negative user":  {NodeID: "node-a", UserID: -1, InfoHash: hashN(2), FileIndex: 0},
		"preset state":   {NodeID: "node-a", UserID: 7, InfoHash: hashN(2), FileIndex: 0, State: Active},
		"preset claim":   {NodeID: "node-a", UserID: 7, InfoHash: hashN(2), FileIndex: 0, ClaimInstance: "x", ClaimEpoch: 1},
	} {
		if _, err := f.store.Enqueue(ctx, bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: Enqueue err=%v, want ErrInvalid", name, err)
		}
	}
	if _, err := f.store.Enqueue(ctx, Job{NodeID: "node-a", UserID: 7, InfoHash: hashN(1), FileIndex: -2}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate live job err=%v, want ErrConflict", err)
	}
	// The same torrent for another user, or on another node, is a distinct job.
	f.enqueue(t, "node-a", 8, 1)
	f.enqueue(t, "node-b", 7, 1)
}

// A node only ever claims its own jobs, oldest first; another node's queue
// is invisible to it.
func TestClaimNextIsScopedToTheLeaseNode(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	first := f.enqueue(t, "node-a", 1, 1)
	second := f.enqueue(t, "node-a", 1, 2)
	f.enqueue(t, "node-b", 1, 3)
	b := f.acquire(t, "node-c", time.Minute)
	if _, err := f.store.ClaimNext(ctx, b); !errors.Is(err, ErrNoJob) {
		t.Fatalf("node-c ClaimNext err=%v, want ErrNoJob (no job of its own)", err)
	}
	a := f.acquire(t, "node-a", time.Minute)
	got, err := f.store.ClaimNext(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != first.ID || got.State != Active || got.ClaimInstance != a.InstanceID || got.ClaimEpoch != a.Epoch || got.FencingToken != 1 {
		t.Fatalf("claimed=%+v, want the oldest node-a job active under %s/%d, token 1", got, a.InstanceID, a.Epoch)
	}
	next, err := f.store.ClaimNext(ctx, a)
	if err != nil || next.ID != second.ID {
		t.Fatalf("second claim=%+v err=%v, want job %d", next, err, second.ID)
	}
	// The live instance does not re-claim what it already holds.
	if _, err := f.store.ClaimNext(ctx, a); !errors.Is(err, ErrNoJob) {
		t.Fatalf("third claim err=%v, want ErrNoJob", err)
	}
}

func TestClaimNextRefusesInvalidOrLostLeases(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	job := f.enqueue(t, "node-a", 1, 1)
	if _, err := f.store.ClaimNext(ctx, nodelease.Lease{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("zero lease err=%v, want ErrInvalid", err)
	}
	a := f.acquire(t, "node-a", time.Minute)
	forged := a
	forged.InstanceID = "forged-instance"
	if _, err := f.store.ClaimNext(ctx, forged); !errors.Is(err, ErrLeaseLost) || !errors.Is(err, nodelease.ErrLeaseLost) {
		t.Fatalf("forged instance err=%v, want ErrLeaseLost", err)
	}
	if err := f.nodes.Release(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ClaimNext(ctx, a); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("released lease err=%v, want ErrLeaseLost", err)
	}
	if got := f.get(t, job.ID); got.State != Queued || got.ClaimInstance != "" || got.FencingToken != 0 {
		t.Fatalf("refused claims wrote: %+v", got)
	}
	// With nothing to claim, a dead lease must still not look like an idle
	// queue: the worker has to learn it lost the node.
	empty := f.acquire(t, "node-empty", time.Minute)
	if err := f.nodes.Release(ctx, empty); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ClaimNext(ctx, empty); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("dead lease on an empty queue err=%v, want ErrLeaseLost (not ErrNoJob)", err)
	}
}

// Workers of the same live instance claim concurrently without ever taking
// the same job twice (SKIP LOCKED).
func TestConcurrentClaimsNeverDoubleClaim(t *testing.T) {
	f := newFixture(t)
	const jobs, workers = 12, 6
	for i := 0; i < jobs; i++ {
		f.enqueue(t, "node-a", 1, i+1)
	}
	a := f.acquire(t, "node-a", time.Minute)
	var mu sync.Mutex
	seen := map[int64]int{}
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				j, err := f.store.ClaimNext(context.Background(), a)
				if errors.Is(err, ErrNoJob) {
					return
				}
				if err != nil {
					errs <- err
					return
				}
				mu.Lock()
				seen[j.ID]++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent claim: %v", err)
	}
	if len(seen) != jobs {
		t.Fatalf("claimed %d distinct jobs, want %d", len(seen), jobs)
	}
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("job %d claimed %d times", id, n)
		}
	}
}

func TestForNodeListsOnlyThatNode(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.enqueue(t, "node-a", 1, 1)
	f.enqueue(t, "node-a", 2, 2)
	f.enqueue(t, "node-b", 1, 3)
	got, err := f.store.ForNode(ctx, "node-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].NodeID != "node-a" || got[1].NodeID != "node-a" || got[0].ID >= got[1].ID {
		t.Fatalf("ForNode(node-a)=%+v, want its two jobs in order", got)
	}
	if _, err := f.store.ForNode(ctx, "Bad Node"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ForNode invalid id err=%v, want ErrInvalid", err)
	}
}

// A job locked by another claim in flight is skipped, not waited for: the
// worker gets the next job at once.
func TestClaimNextSkipsAJobLockedByAnotherClaim(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	first := f.enqueue(t, "node-a", 1, 1)
	second := f.enqueue(t, "node-a", 1, 2)
	a := f.acquire(t, "node-a", time.Minute)
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT 1 FROM node_downloads WHERE id=$1 FOR UPDATE`, first.ID); err != nil {
		t.Fatal(err)
	}
	bounded, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	got, err := f.store.ClaimNext(bounded, a)
	if err != nil || got.ID != second.ID {
		t.Fatalf("ClaimNext with the oldest job locked = %+v err=%v, want job %d without waiting", got, err, second.ID)
	}
}
