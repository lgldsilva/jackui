package publicationintent

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// The Drive cannot check a fencing token, so the only fence on a provider
// effect is the local one: once no renewal has been confirmed for a TTL —
// counted from the START of the last confirmed renewal, which the database's
// expiry can only follow — the operation context ends, even while the next
// renewal is still blocked. Otherwise a stale worker keeps uploading after
// another worker may have claimed the intent.
func TestAHungRenewalEndsTheEffectsAtTheLocalDeadline(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in, err := store.Create(ctx, stagedFixture())
	if err != nil {
		t.Fatal(err)
	}
	const ttl = 3 * time.Second
	claimed, err := store.Claim(ctx, in.ID, nodeLeaseOf(t, db, in.SourceNodeID), "worker-deadline", ttl)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	k, err := startLeaseHeartbeat(ctx, store, leaseFor(t, claimed), ttl, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = k.stop() }()
	// Every later renewal blocks on the intent's row.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT 1 FROM publication_intents WHERE id=$1 FOR UPDATE`, in.ID); err != nil {
		t.Fatal(err)
	}
	effects := k.fenced()
	select {
	case <-effects.Done():
	case <-time.After(ttl + 3*time.Second):
		t.Fatal("the effect context outlived the lease by seconds")
	}
	if took := time.Since(start); took > ttl+500*time.Millisecond {
		t.Fatalf("effects ended %v after the confirmed renewal began, want by its TTL (%v)", took, ttl)
	}
	if !errors.Is(k.err(), ErrLeaseLost) {
		t.Fatalf("keeper err=%v, want ErrLeaseLost", k.err())
	}
}

// A renewal that cannot even start — queued behind a slow commit holding the
// keeper's op lock — still cannot keep the effects alive past the deadline.
func TestARenewalQueuedBehindACommitStillEndsTheEffectsAtTheDeadline(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in, err := store.Create(ctx, stagedFixture())
	if err != nil {
		t.Fatal(err)
	}
	const ttl = 2 * time.Second
	claimed, err := store.Claim(ctx, in.ID, nodeLeaseOf(t, db, in.SourceNodeID), "worker-deadline", ttl)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	k, err := startLeaseHeartbeat(ctx, store, leaseFor(t, claimed), ttl, nil)
	if err != nil {
		t.Fatal(err)
	}
	k.op.Lock() // a commit that never returns
	select {
	case <-k.fenced().Done():
	case <-time.After(ttl + 2*time.Second):
		t.Fatal("the effect context outlived the lease")
	}
	if took := time.Since(start); took > ttl+500*time.Millisecond {
		t.Fatalf("effects ended %v after the confirmed renewal began, want by its TTL (%v)", took, ttl)
	}
	if !errors.Is(k.err(), ErrLeaseLost) {
		t.Fatalf("keeper err=%v, want ErrLeaseLost", k.err())
	}
	k.op.Unlock()
	_, _ = k.stop()
}

// A healthy heartbeat keeps re-arming the deadline: effects outlive several
// TTLs while renewals succeed.
func TestConfirmedRenewalsKeepTheEffectsAlive(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in, err := store.Create(ctx, stagedFixture())
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, in.ID, nodeLeaseOf(t, db, in.SourceNodeID), "worker-deadline", 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	k, err := startLeaseHeartbeat(ctx, store, leaseFor(t, claimed), 2*time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-k.fenced().Done():
		t.Fatalf("effects ended under a healthy heartbeat: %v", k.err())
	case <-time.After(5 * time.Second):
	}
	if _, err := k.stop(); err != nil {
		t.Fatalf("stop err=%v", err)
	}
}

// A slow renewal that is confirmed counts from when it STARTED: the database
// may have set its expiry at any moment after the request left, so counting
// from the answer would let the local deadline outlive the real lease.
func TestASlowConfirmedRenewalCountsFromItsStart(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in, err := store.Create(ctx, stagedFixture())
	if err != nil {
		t.Fatal(err)
	}
	const ttl = 3 * time.Second
	claimed, err := store.Claim(ctx, in.ID, nodeLeaseOf(t, db, in.SourceNodeID), "worker-deadline", ttl)
	if err != nil {
		t.Fatal(err)
	}
	k, err := startLeaseHeartbeat(ctx, store, leaseFor(t, claimed), ttl, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = k.stop() }()
	k.mu.Lock()
	first := k.deadline
	k.mu.Unlock()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT 1 FROM publication_intents WHERE id=$1 FOR UPDATE`, in.ID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1800 * time.Millisecond) // the renewal at ~TTL/3 waits on the row
	released := time.Now()
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var next time.Time
	for wait := time.Now().Add(time.Second); time.Now().Before(wait); time.Sleep(10 * time.Millisecond) {
		k.mu.Lock()
		next = k.deadline
		k.mu.Unlock()
		if next.After(first) {
			break
		}
	}
	if !next.After(first) {
		t.Fatalf("the slow renewal was not confirmed (err=%v)", k.err())
	}
	if limit := released.Add(ttl - 300*time.Millisecond); next.After(limit) {
		t.Fatalf("deadline %v counts from the answer (released %v), want from the renewal's start", next.Sub(released), ttl)
	}
}

// A commit the deadline cuts off reports the lost lease (resumable), not the
// cancellation it caused.
func TestACommitCutOffByTheDeadlineReportsTheLostLease(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in, err := store.Create(ctx, stagedFixture())
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, in.ID, nodeLeaseOf(t, db, in.SourceNodeID), "worker-deadline", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	k, err := startLeaseHeartbeat(ctx, store, leaseFor(t, claimed), time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = k.stop() }()
	slow := func(Lease) (Intent, error) { <-k.ctx.Done(); return Intent{}, k.ctx.Err() }
	if _, err := k.commit(slow); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("commit err=%v, want ErrLeaseLost", err)
	}
}

// The same for a journal commit that hands back the next lease.
func TestALeaseCommitCutOffByTheDeadlineReportsTheLostLease(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in, err := store.Create(ctx, stagedFixture())
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, in.ID, nodeLeaseOf(t, db, in.SourceNodeID), "worker-deadline", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	k, err := startLeaseHeartbeat(ctx, store, leaseFor(t, claimed), time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = k.stop() }()
	slow := func(Lease) (Lease, error) { <-k.ctx.Done(); return Lease{}, k.ctx.Err() }
	if err := k.commitLease(slow); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("commitLease err=%v, want ErrLeaseLost", err)
	}
}

// A terminal failure whose own Fail is fenced (the lease was lost meanwhile)
// is reported with the lost lease too, so a worker resumes the intent at
// once instead of backing it off: the intent is not failed.
func TestATerminalFailureThatCannotPersistReportsTheLostLease(t *testing.T) {
	content := []byte("staged bytes of the manifest")
	store, executor, _, stager, _, created := executorFixture(t, content)
	stager.reader = func(string) (io.ReadCloser, error) {
		if _, err := store.db.ExecContext(context.Background(), `UPDATE publication_intents SET fencing_token = fencing_token + 1 WHERE id = $1`, created.ID); err != nil {
			return nil, err
		}
		return io.NopCloser(strings.NewReader("other bytes, same length!!!!")), nil
	}
	_, err := executor.Execute(context.Background(), 0, created.ID, "worker-fenced")
	if !errors.Is(err, ErrSourceMismatch) || !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("err=%v, want the mismatch AND the lost lease", err)
	}
	if got, gerr := store.Get(context.Background(), created.ID); gerr != nil || got.State == Failed {
		t.Fatalf("state=%s err=%v, want the intent left resumable", got.State, gerr)
	}
}
