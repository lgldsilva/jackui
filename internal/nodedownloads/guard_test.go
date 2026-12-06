package nodedownloads

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/lgldsilva/jackui/internal/nodelease"
)

func pgCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// activeJob is one node-a job claimed by a live node-a instance.
func activeJob(t *testing.T) (fixture, Job) {
	t.Helper()
	f := newFixture(t)
	f.enqueue(t, "node-a", 1, 1)
	a := f.acquire(t, "node-a", time.Minute)
	j, err := f.store.ClaimNext(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	return f, j
}

// The database refuses, on its own, the raw writes that would break node
// ownership: the Go store is not the only writer it trusts.
func TestRawSQLCannotBreakNodeOwnership(t *testing.T) {
	for _, tc := range []struct {
		name, code, query string
	}{
		{"move the job to another node", "P0001", `UPDATE node_downloads SET node_id='node-b' WHERE id=$1`},
		{"forge the claim instance", "P0001", `UPDATE node_downloads SET claim_instance='forged' WHERE id=$1`},
		// A well-shaped re-claim (newer epoch, new token) passes the ownership
		// guard; only the node fence knows no such instance holds the node.
		{"forge a well-shaped re-claim", "JKN01", `UPDATE node_downloads SET claim_instance='forged', claim_epoch=claim_epoch+1, fencing_token=fencing_token+1 WHERE id=$1`},
		{"same instance, older epoch", "P0001", `UPDATE node_downloads SET claim_epoch=claim_epoch-1 WHERE id=$1`},
		{"older epoch with a new token", "P0001", `UPDATE node_downloads SET claim_epoch=claim_epoch-1, claim_instance='older', fencing_token=fencing_token+1 WHERE id=$1`},
		{"regress the claim epoch", "P0001", `UPDATE node_downloads SET claim_epoch=claim_epoch-1, claim_instance='older' WHERE id=$1`},
		{"re-claim without a new epoch", "P0001", `UPDATE node_downloads SET claim_instance='other', fencing_token=fencing_token+1 WHERE id=$1`},
		{"re-claim without a new token", "P0001", `UPDATE node_downloads SET claim_instance='other', claim_epoch=claim_epoch+1 WHERE id=$1`},
		{"delete an active job", "P0001", `DELETE FROM node_downloads WHERE id=$1`},
		{"hand the job to another user", "P0001", `UPDATE node_downloads SET user_id=user_id+1 WHERE id=$1`},
		{"swap the torrent", "P0001", `UPDATE node_downloads SET info_hash=repeat('b',40) WHERE id=$1`},
		{"swap the file", "P0001", `UPDATE node_downloads SET file_index=file_index+1 WHERE id=$1`},
		{"renumber the job", "P0001", `UPDATE node_downloads SET id=id+1000 WHERE id=$1`},
		{"rewrite the queue position", "P0001", `UPDATE node_downloads SET created_at=created_at-interval '1 day' WHERE id=$1`},
		{"drop the claim", "P0001", `UPDATE node_downloads SET claim_instance=NULL, claim_epoch=NULL WHERE id=$1`},
		{"requeue by dropping the claim", "P0001", `UPDATE node_downloads SET state='queued', claim_instance=NULL, claim_epoch=NULL, fencing_token=fencing_token+1 WHERE id=$1`},
		{"regress the fencing token", "P0001", `UPDATE node_downloads SET fencing_token=fencing_token-1 WHERE id=$1`},
		{"bump the token without a new claim", "P0001", `UPDATE node_downloads SET fencing_token=fencing_token+1 WHERE id=$1`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, j := activeJob(t)
			_, err := f.db.ExecContext(context.Background(), tc.query, j.ID)
			if code := pgCode(err); code != tc.code {
				t.Fatalf("err=%v (SQLSTATE %q), want %s", err, code, tc.code)
			}
		})
	}
}

// A job cannot be born claimed by a forged instance, queued with a claim, or
// active without one.
func TestRawInsertCannotBeBornClaimed(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.acquire(t, "node-a", time.Minute)
	const insert = `INSERT INTO node_downloads (node_id, user_id, info_hash, file_index, state, claim_instance, claim_epoch, fencing_token)
	 VALUES ('node-a', 1, $1, 0, $2, $3, $4, 1)`
	if _, err := f.db.ExecContext(ctx, insert, hashN(1), "active", "forged", a.Epoch); pgCode(err) != "JKN01" {
		t.Fatalf("INSERT claimed by a forged instance err=%v, want the node fence (JKN01)", err)
	}
	if _, err := f.db.ExecContext(ctx, insert, hashN(2), "queued", a.InstanceID, a.Epoch); pgCode(err) != "23514" {
		t.Fatalf("INSERT queued with a claim err=%v, want the CHECK (23514)", err)
	}
	if _, err := f.db.ExecContext(ctx, `INSERT INTO node_downloads (node_id, user_id, info_hash, file_index, state)
	 VALUES ('node-a', 1, $1, 0, 'active')`, hashN(3)); pgCode(err) != "23514" {
		t.Fatalf("INSERT active without a claim err=%v, want the CHECK (23514)", err)
	}
}

// The node fence is the one shared with publication intents: a write under a
// claim whose node lease expired is refused even with no newer instance.
func TestSetStateAfterNodeLeaseExpiryIsFenced(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.enqueue(t, "node-a", 1, 1)
	a := f.acquire(t, "node-a", 2*time.Second)
	held, err := f.store.ClaimNext(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2200 * time.Millisecond)
	if _, err := f.store.SetState(ctx, a, held.ID, Completed); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("SetState after the node lease expired err=%v, want ErrLeaseLost", err)
	}
	if got := f.get(t, held.ID); got.State != Active {
		t.Fatalf("fenced SetState wrote: %+v", got)
	}
}

// The legacy downloads table is untouched: old binaries never see these jobs.
func TestLegacyDownloadsTableIsUntouched(t *testing.T) {
	f, _ := activeJob(t)
	var n int
	if err := f.db.QueryRowContext(context.Background(), `SELECT count(*) FROM downloads`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("downloads has %d row(s), want node jobs kept out of the legacy queue", n)
	}
}

// A finished job is final: no state change, no new claim, no token change.
func TestRawSQLCannotReopenAFinishedJob(t *testing.T) {
	for _, q := range []string{
		`UPDATE node_downloads SET state='active' WHERE id=$1`,
		`UPDATE node_downloads SET state='failed' WHERE id=$1`,
		`UPDATE node_downloads SET fencing_token=fencing_token+1 WHERE id=$1`,
		`UPDATE node_downloads SET user_id=user_id+1 WHERE id=$1`,
		`UPDATE node_downloads SET id=id+1000 WHERE id=$1`,
	} {
		f, j := activeJob(t)
		ctx := context.Background()
		if _, err := f.store.SetState(ctx, mustLeaseOf(t, f, j), j.ID, Completed); err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.ExecContext(ctx, q, j.ID); pgCode(err) != "P0001" {
			t.Fatalf("%s on a completed job err=%v, want P0001", q, err)
		}
	}
}

// TRUNCATE does not fire row triggers, so it gets its own guard: it may empty
// an idle queue (tests do) but not wipe active jobs.
func TestTruncateRefusesWhileAJobIsActive(t *testing.T) {
	f, j := activeJob(t)
	ctx := context.Background()
	if _, err := f.db.ExecContext(ctx, `TRUNCATE node_downloads`); pgCode(err) != "P0001" {
		t.Fatalf("TRUNCATE with an active job err=%v, want P0001", err)
	}
	if _, err := f.store.SetState(ctx, mustLeaseOf(t, f, j), j.ID, Completed); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(ctx, `TRUNCATE node_downloads`); err != nil {
		t.Fatalf("TRUNCATE of an idle queue: %v", err)
	}
}

// mustLeaseOf rebuilds the live lease that claimed j (activeJob's node-a).
func mustLeaseOf(t *testing.T, f fixture, j Job) nodelease.Lease {
	t.Helper()
	return nodelease.Lease{NodeID: j.NodeID, InstanceID: j.ClaimInstance, Epoch: j.ClaimEpoch}
}

// Even a well-formed re-claim (the node's live new instance, newer epoch,
// higher token) cannot reopen a finished job.
func TestWellFormedReclaimCannotReopenAFinishedJob(t *testing.T) {
	f, j := activeJob(t)
	ctx := context.Background()
	old := mustLeaseOf(t, f, j)
	if _, err := f.store.SetState(ctx, old, j.ID, Completed); err != nil {
		t.Fatal(err)
	}
	next := f.takeOver(t, old)
	_, err := f.db.ExecContext(ctx, `UPDATE node_downloads SET claim_instance=$2, claim_epoch=$3, fencing_token=fencing_token+1 WHERE id=$1`,
		j.ID, next.InstanceID, next.Epoch)
	if pgCode(err) != "P0001" {
		t.Fatalf("well-formed re-claim of a completed job err=%v, want P0001", err)
	}
}
