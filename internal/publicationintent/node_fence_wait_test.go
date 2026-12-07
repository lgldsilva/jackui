package publicationintent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/nodelease"
)

// An intent's source node must be a valid node identity (the 0018 rule), or
// no node lease could ever claim it.
func TestPostgresCreateRefusesInvalidSourceNodeID(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, bad := range []string{"Node-A", "host.lan", "node_1", "-node", " node"} {
		in := stagedFixture()
		in.SourceNodeID = bad
		if _, err := store.Create(ctx, in); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Create with source node %q err=%v, want ErrInvalid", bad, err)
		}
	}
	_, err = db.ExecContext(ctx, `INSERT INTO publication_intents
	 (id,idempotency_key,owner_id,source_node_id,source_path,asset_id,asset_version,destination_id,target_account_id,
	  content_size,content_digest_algorithm,content_digest,state,revision)
	 VALUES ('intent-bad-node','key-bad-node',0,'host.lan','/staging/x','asset','v1','dest','acct',1,'sha256',repeat('a',64),'staged',1)`)
	if code := pgCode(err); code != "23514" {
		t.Fatalf("raw INSERT with an invalid source node err=%v (SQLSTATE %q), want the CHECK (23514)", err, code)
	}
}

// The fence's expiry test runs AFTER its node-row lock wait: a leased write
// queued behind a holder that ends WITHOUT changing the row (rollback) while
// the node lease expires is refused. Folding the expiry into the locking
// statement's WHERE would pass it (PostgreSQL does not re-evaluate it then).
func TestPostgresIntentFenceJudgesExpiryAfterALockWaitThatChangedNothing(t *testing.T) {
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
	node, err := nodeStore(t, db).Acquire(ctx, in.SourceNodeID, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, in.ID, node, "worker-lock-wait", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	holder, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback() }()
	var pid int
	if err := holder.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if _, err := holder.ExecContext(ctx, `SELECT 1 FROM node_instances WHERE node_id=$1 FOR NO KEY UPDATE`, in.SourceNodeID); err != nil {
		t.Fatal(err)
	}
	lease := leaseFor(t, claimed)
	done := make(chan error, 1)
	go func() {
		_, err := store.Renew(ctx, lease, time.Minute)
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))`, pid).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("leased write did not wait for the node-row holder: err=%v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("leased write never blocked behind the node-row holder")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The test only discriminates if the write queued while the node lease
	// was still live (otherwise its first evaluation already refuses).
	var live bool
	if err := db.QueryRowContext(ctx, `SELECT lease_expires_at > clock_timestamp() FROM node_instances WHERE node_id=$1`, in.SourceNodeID).Scan(&live); err != nil || !live {
		t.Fatalf("node lease live once the write queued=%t err=%v: the setup was too slow for the 2s TTL", live, err)
	}
	time.Sleep(2200 * time.Millisecond) // the node lease expires while the write waits
	if err := holder.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !isNodeLeaseLost(err) {
		t.Fatalf("Renew after waiting past the node lease expiry err=%v, want ErrNodeLeaseLost", err)
	}
}

// A fenced write holds the source node's row share-locked until it commits:
// a takeover of an expired node lease waits for that commit instead of
// interleaving with it, then takes over at epoch+1.
func TestPostgresIntentFenceSerializesWithNodeTakeover(t *testing.T) {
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
	nodes := nodeStore(t, db)
	node, err := nodes.Acquire(ctx, in.SourceNodeID, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Claim(ctx, in.ID, node, "worker-serialize", time.Minute); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	var holder int
	if err := tx.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&holder); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE publication_intents SET updated_at=clock_timestamp() WHERE id=$1`, in.ID); err != nil {
		t.Fatalf("fenced write under the live node lease: %v", err)
	}
	time.Sleep(2200 * time.Millisecond) // the node lease is now expired, the fenced tx still open
	type result struct {
		l   nodelease.Lease
		err error
	}
	done := make(chan result, 1)
	go func() {
		l, err := nodes.Acquire(ctx, in.SourceNodeID, time.Minute)
		done <- result{l, err}
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))`, holder).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			break
		}
		select {
		case r := <-done:
			t.Fatalf("takeover did not wait for the fenced commit: lease=%+v err=%v", r.l, r.err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("takeover never blocked behind the fenced write")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r.err != nil || r.l.Epoch != node.Epoch+1 {
		t.Fatalf("takeover after the fenced commit: lease=%+v err=%v, want epoch %d", r.l, r.err, node.Epoch+1)
	}
}

// The fence judges the node lease at WRITE time (clock_timestamp()), not at
// the start of the writing transaction (now()): a transaction opened while
// the node lease was live and writing after it expired is refused.
func TestPostgresIntentFenceJudgesNodeExpiryAtWriteTime(t *testing.T) {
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
	node, err := nodeStore(t, db).Acquire(ctx, in.SourceNodeID, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Claim(ctx, in.ID, node, "worker-write-time", time.Minute); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	var live bool
	if err := tx.QueryRowContext(ctx, `SELECT lease_expires_at > now() FROM node_instances WHERE node_id=$1`, in.SourceNodeID).Scan(&live); err != nil || !live {
		t.Fatalf("node lease live at transaction start=%t err=%v, want live", live, err)
	}
	time.Sleep(2200 * time.Millisecond)
	_, err = tx.ExecContext(ctx, `UPDATE publication_intents SET updated_at=clock_timestamp() WHERE id=$1`, in.ID)
	if code := pgCode(err); code != nodeFenceSQLState {
		t.Fatalf("write after the node lease expired err=%v (SQLSTATE %q), want the node fence", err, code)
	}
}
