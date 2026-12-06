package nodelease

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func newStore(t *testing.T) (*Store, *sql.DB) {
	t.Helper()
	db := dbtest.NewIsolatedDB(t)
	s, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	return s, db
}

func rowFor(t *testing.T, db *sql.DB, nodeID string) (instance string, epoch int64, ok bool) {
	t.Helper()
	err := db.QueryRowContext(context.Background(),
		`SELECT instance_id, epoch FROM node_instances WHERE node_id=$1`, nodeID).Scan(&instance, &epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return instance, epoch, true
}

func mustAcquire(t *testing.T, s *Store, nodeID string, ttl time.Duration) Lease {
	t.Helper()
	l, err := s.Acquire(context.Background(), nodeID, ttl)
	if err != nil {
		t.Fatalf("Acquire(%s): %v", nodeID, err)
	}
	return l
}

// expire ends the lease now through the package's own door (Release), so the
// tests that need an expired holder do not depend on sleeps.
func expire(t *testing.T, s *Store, l Lease) {
	t.Helper()
	if err := s.Release(context.Background(), l); err != nil {
		t.Fatalf("Release: %v", err)
	}
}

func TestAcquireFreshNodeStartsAtEpochOne(t *testing.T) {
	s, db := newStore(t)
	l := mustAcquire(t, s, "arm-edge", time.Minute)
	if l.NodeID != "arm-edge" || len(l.InstanceID) != 32 || l.Epoch != 1 {
		t.Fatalf("lease=%+v, want arm-edge, a generated 128-bit instance id, epoch 1", l)
	}
	if inst, epoch, ok := rowFor(t, db, "arm-edge"); !ok || inst != l.InstanceID || epoch != 1 {
		t.Fatalf("row=(%q,%d,%v), want the persisted holder %q", inst, epoch, ok, l.InstanceID)
	}
}

// Two processes configured with the same node_id: the second must not start
// acting as that node while the first's lease is live — and neither may the
// same process by calling Acquire again (it must Renew).
func TestAcquireRefusesSecondInstanceWhileLeaseLive(t *testing.T) {
	s, db := newStore(t)
	held := mustAcquire(t, s, "homeserver", time.Minute)
	for i := 0; i < 2; i++ {
		if _, err := s.Acquire(context.Background(), "homeserver", time.Minute); !errors.Is(err, ErrNodeBusy) {
			t.Fatalf("Acquire #%d on a live node err=%v, want ErrNodeBusy", i+2, err)
		}
	}
	if inst, epoch, _ := rowFor(t, db, "homeserver"); inst != held.InstanceID || epoch != 1 {
		t.Fatalf("row=(%q,%d), want the holder %q still at epoch 1", inst, epoch, held.InstanceID)
	}
}

// Every acquisition gets a fresh instance id, so the SAME process acquiring
// again after Release (or expiry) is a normal takeover with epoch+1 — never
// an opaque trigger error, and never a reused (node, instance, epoch) triple.
func TestReacquireAfterReleaseIsATakeoverWithFreshInstance(t *testing.T) {
	s, _ := newStore(t)
	first := mustAcquire(t, s, "homeserver", time.Minute)
	expire(t, s, first)
	second := mustAcquire(t, s, "homeserver", time.Minute)
	if second.Epoch != first.Epoch+1 || second.InstanceID == first.InstanceID {
		t.Fatalf("second=%+v first=%+v, want epoch+1 with a new instance id", second, first)
	}
}

// A takeover after expiry advances the epoch, and every door of the old
// holder (Renew, Release, Fence) is closed afterwards.
func TestAcquireAfterExpiryTakesOverWithHigherEpochAndFencesOldHolder(t *testing.T) {
	s, db := newStore(t)
	ctx := context.Background()
	old := mustAcquire(t, s, "arm-edge", time.Second)
	time.Sleep(1200 * time.Millisecond) // natural expiry, judged by the DB clock
	next := mustAcquire(t, s, "arm-edge", time.Minute)
	if next.Epoch != old.Epoch+1 {
		t.Fatalf("takeover epoch=%d, want %d", next.Epoch, old.Epoch+1)
	}
	if _, err := s.Renew(ctx, old, time.Minute); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("old Renew err=%v, want ErrLeaseLost", err)
	}
	if err := s.Release(ctx, old); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("old Release err=%v, want ErrLeaseLost", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.Fence(ctx, tx, old); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("old Fence err=%v, want ErrLeaseLost", err)
	}
	if err := s.Fence(ctx, tx, next); err != nil {
		t.Fatalf("new holder Fence: %v", err)
	}
}

// An expired lease that nobody took over is still lost: Renew must not
// resurrect it (another instance may be about to acquire).
func TestRenewAfterExpiryIsLost(t *testing.T) {
	s, _ := newStore(t)
	l := mustAcquire(t, s, "arm-edge", time.Second)
	time.Sleep(1200 * time.Millisecond)
	if _, err := s.Renew(context.Background(), l, time.Minute); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("Renew after expiry err=%v, want ErrLeaseLost", err)
	}
}

func TestRenewExtendsOnlyTheCurrentHolder(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	l := mustAcquire(t, s, "arm-edge", 2*time.Second)
	renewed, err := s.Renew(ctx, l, time.Minute)
	if err != nil {
		t.Fatalf("Renew: %v", err)
	}
	if renewed.Epoch != l.Epoch || renewed.InstanceID != l.InstanceID || !renewed.ExpiresAt.After(l.ExpiresAt) {
		t.Fatalf("renewed=%+v from %+v, want same epoch/instance with a later expiry", renewed, l)
	}
	forged := l
	forged.InstanceID = "instance-forged"
	if _, err := s.Renew(ctx, forged, time.Minute); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("forged instance Renew err=%v, want ErrLeaseLost", err)
	}
	stale := l
	stale.Epoch = l.Epoch + 7
	if _, err := s.Renew(ctx, stale, time.Minute); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("wrong epoch Renew err=%v, want ErrLeaseLost", err)
	}
}

// Release frees the identity immediately but keeps the row, so the epoch is
// never reset: the next holder fences everything the released one held.
func TestReleaseKeepsEpochMonotonic(t *testing.T) {
	s, _ := newStore(t)
	a := mustAcquire(t, s, "homeserver", time.Minute)
	expire(t, s, a)
	if err := s.Release(context.Background(), a); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("second Release err=%v, want ErrLeaseLost", err)
	}
	b := mustAcquire(t, s, "homeserver", time.Minute)
	if b.Epoch != a.Epoch+1 {
		t.Fatalf("epoch after release=%d, want %d", b.Epoch, a.Epoch+1)
	}
}

func raceAcquire(s *Store, nodeID string, n int) (wins, busy int, other []error) {
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = s.Acquire(context.Background(), nodeID, time.Minute)
		}(i)
	}
	wg.Wait()
	for _, err := range errs {
		switch {
		case err == nil:
			wins++
		case errors.Is(err, ErrNodeBusy):
			busy++
		default:
			other = append(other, err)
		}
	}
	return wins, busy, other
}

// Many instances race for a fresh node identity: exactly one wins, and the
// losers do not advance the epoch.
func TestConcurrentAcquireHasExactlyOneWinner(t *testing.T) {
	s, db := newStore(t)
	const n = 8
	wins, busy, other := raceAcquire(s, "arm-edge", n)
	if wins != 1 || busy != n-1 || len(other) != 0 {
		t.Fatalf("wins=%d busy=%d other=%v, want exactly one winner", wins, busy, other)
	}
	if _, epoch, _ := rowFor(t, db, "arm-edge"); epoch != 1 {
		t.Fatalf("epoch=%d, want 1", epoch)
	}
}

// The takeover race over an EXPIRED lease (the ON CONFLICT DO UPDATE path,
// where losers wait on the row lock and re-evaluate expiry on the winner's
// fresh version): exactly one winner, epoch advanced by exactly one.
func TestConcurrentTakeoverOfExpiredLeaseHasExactlyOneWinner(t *testing.T) {
	s, db := newStore(t)
	expire(t, s, mustAcquire(t, s, "arm-edge", time.Minute))
	const n = 16
	wins, busy, other := raceAcquire(s, "arm-edge", n)
	if wins != 1 || busy != n-1 || len(other) != 0 {
		t.Fatalf("wins=%d busy=%d other=%v, want exactly one winner", wins, busy, other)
	}
	if _, epoch, _ := rowFor(t, db, "arm-edge"); epoch != 2 {
		t.Fatalf("epoch=%d, want 2 (one takeover)", epoch)
	}
}

func backendPID(t *testing.T, tx *sql.Tx) int {
	t.Helper()
	var pid int
	if err := tx.QueryRowContext(context.Background(), `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	return pid
}

// waitForBlockedBy blocks until some backend is blocked BY holderPID (the
// transaction holding the node row lock), so a test proves the blocking
// instead of assuming it from a delay — and an unrelated lock wait elsewhere
// on the shared server cannot satisfy it.
func waitForBlockedBy(t *testing.T, db *sql.DB, holderPID int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		if err := db.QueryRowContext(context.Background(), `SELECT count(*) FROM pg_stat_activity
		 WHERE $1 = ANY(pg_blocking_pids(pid))`, holderPID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no backend was ever blocked by pid %d", holderPID)
}

// A commit fenced by the live holder serializes with a takeover: an Acquire
// that starts while the fenced transaction is open demonstrably WAITS on the
// row lock and wins only after that transaction commits — judging expiry at
// the time it gets the row.
func TestFenceSerializesWithTakeover(t *testing.T) {
	s, db := newStore(t)
	ctx := context.Background()
	old := mustAcquire(t, s, "arm-edge", 3*time.Second)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.Fence(ctx, tx, old); err != nil {
		t.Fatalf("Fence: %v", err)
	}
	holder := backendPID(t, tx)
	type result struct {
		l   Lease
		err error
	}
	done := make(chan result, 1)
	go func() {
		l, err := s.Acquire(context.Background(), "arm-edge", time.Minute)
		done <- result{l, err}
	}()
	// The takeover starts while the lease is still LIVE and waits on the
	// row; the lease then expires during the wait. Expiry must be judged
	// when the row is finally obtained (clock_timestamp() after the wait),
	// not when the statement started (now()) — or the takeover would see a
	// live lease and fail ErrNodeBusy.
	waitForBlockedBy(t, db, holder)
	// Guard the test's own premise: if the lease were already expired here,
	// the test would pass with now() too and stop discriminating.
	var live bool
	if err := db.QueryRowContext(ctx, `SELECT lease_expires_at > clock_timestamp() FROM node_instances
	 WHERE node_id = 'arm-edge'`).Scan(&live); err != nil {
		t.Fatal(err)
	}
	if !live {
		t.Fatal("the lease had already expired when the takeover blocked; the test no longer distinguishes now() from clock_timestamp()")
	}
	time.Sleep(3200 * time.Millisecond)
	select {
	case r := <-done:
		t.Fatalf("takeover returned (%+v, %v) while the fenced transaction was still open", r.l, r.err)
	default:
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r.err != nil || r.l.Epoch != old.Epoch+1 {
		t.Fatalf("takeover after commit=(%+v, %v), want epoch %d", r.l, r.err, old.Epoch+1)
	}
}

// Fence racing an in-flight takeover: the fence waits on the takeover's row
// lock and, once it commits, re-checks the NEW row version and refuses —
// never fencing a commit on the old holder's word.
func TestFenceDuringTakeoverSeesTheNewHolder(t *testing.T) {
	s, db := newStore(t)
	ctx := context.Background()
	old := mustAcquire(t, s, "arm-edge", time.Minute)
	takeover, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = takeover.Rollback() }()
	// A takeover in progress (what Acquire's UPSERT does, held open).
	if _, err := takeover.ExecContext(ctx, `UPDATE node_instances SET instance_id = 'taking-over', epoch = epoch + 1
	 WHERE node_id = 'arm-edge'`); err != nil {
		t.Fatal(err)
	}
	holder := backendPID(t, takeover)
	fenced := make(chan error, 1)
	go func() {
		tx, err := db.BeginTx(context.Background(), nil)
		if err != nil {
			fenced <- err
			return
		}
		defer func() { _ = tx.Rollback() }()
		fenced <- s.Fence(context.Background(), tx, old)
	}()
	waitForBlockedBy(t, db, holder)
	if err := takeover.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-fenced; !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("Fence by the old holder err=%v, want ErrLeaseLost after the takeover committed", err)
	}
}

// The holder's own Fence share-locks the row, so its Renew/Release WAIT for
// that transaction. If the lease expires during the wait, Renew must judge
// expiry AFTER obtaining the row and refuse — never resurrect an expired
// lease (a waiting takeover would otherwise lose to it). Release likewise.
func TestRenewAndReleaseBehindOwnFenceJudgeExpiryAfterTheWait(t *testing.T) {
	for _, op := range []string{"renew", "release"} {
		t.Run(op, func(t *testing.T) {
			s, db := newStore(t)
			ctx := context.Background()
			l := mustAcquire(t, s, "arm-edge", time.Second)
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			if err := s.Fence(ctx, tx, l); err != nil {
				t.Fatalf("Fence: %v", err)
			}
			holder := backendPID(t, tx)
			done := make(chan error, 1)
			go func() {
				if op == "renew" {
					_, err := s.Renew(context.Background(), l, time.Minute)
					done <- err
					return
				}
				done <- s.Release(context.Background(), l)
			}()
			waitForBlockedBy(t, db, holder)
			time.Sleep(1200 * time.Millisecond) // expires while the call waits
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; !errors.Is(err, ErrLeaseLost) {
				t.Fatalf("%s after waiting past expiry err=%v, want ErrLeaseLost", op, err)
			}
		})
	}
}

func TestInvalidInputsAreRefusedBeforeAnyWrite(t *testing.T) {
	s, db := newStore(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name, node string
		ttl        time.Duration
	}{
		{"blank node", "", time.Minute},
		{"uppercase node", "ARM", time.Minute},
		{"node with slash", "arm/edge", time.Minute},
		{"node too long", "a234567890123456789012345678901234567890123456789012345678901234", time.Minute},
		{"ttl too short", "arm", 500 * time.Millisecond},
		{"ttl too long", "arm", time.Hour},
	} {
		if _, err := s.Acquire(ctx, tc.node, tc.ttl); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err=%v, want ErrInvalid", tc.name, err)
		}
	}
	//nolint:staticcheck // a nil context is the case under test
	if _, err := s.Acquire(nil, "arm", time.Minute); !errors.Is(err, ErrInvalid) {
		t.Errorf("nil ctx: err=%v, want ErrInvalid", err)
	}
	if _, err := s.Renew(ctx, Lease{}, time.Minute); !errors.Is(err, ErrInvalid) {
		t.Errorf("zero lease Renew: err=%v, want ErrInvalid", err)
	}
	if err := s.Release(ctx, Lease{}); !errors.Is(err, ErrInvalid) {
		t.Errorf("zero lease Release: err=%v, want ErrInvalid", err)
	}
	if err := s.Fence(ctx, nil, Lease{NodeID: "arm", InstanceID: "i", Epoch: 1}); !errors.Is(err, ErrInvalid) {
		t.Errorf("nil tx Fence: err=%v, want ErrInvalid", err)
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM node_instances`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("rows=%d after refused inputs, want none", n)
	}
	if _, err := New(nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("New(nil) err=%v, want ErrInvalid", err)
	}
}

func TestValidNodeID(t *testing.T) {
	for id, want := range map[string]bool{
		"homeserver": true, "arm-edge": true, "c1-arm": true, "a": true,
		"": false, "-edge": false, "Edge": false, "arm_edge": false, "arm edge": false, "ä": false, "arm\n": false,
	} {
		if got := ValidNodeID(id); got != want {
			t.Errorf("ValidNodeID(%q)=%v, want %v", id, got, want)
		}
	}
}

func isGuardRefusal(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "P0001"
}

// The SQL guard is a second door: a writer outside this package (raw SQL,
// an older binary) must not move the epoch backwards, sideways, skip it,
// or reset it by deleting/truncating. It guards epoch MONOTONICITY only —
// not exclusion (a raw UPDATE can still rewrite lease_expires_at).
func TestEpochGuardRefusesRawSQLRegressions(t *testing.T) {
	s, db := newStore(t)
	ctx := context.Background()
	expire(t, s, mustAcquire(t, s, "arm-edge", time.Minute))
	holder := mustAcquire(t, s, "arm-edge", time.Minute) // epoch 2: a regression to 1 passes the CHECK
	for _, tc := range []struct{ name, q string }{
		{"epoch bump without takeover", `UPDATE node_instances SET epoch = epoch + 1 WHERE node_id = 'arm-edge'`},
		{"epoch regression", `UPDATE node_instances SET epoch = 1 WHERE node_id = 'arm-edge'`},
		{"takeover without epoch", `UPDATE node_instances SET instance_id = 'instance-b' WHERE node_id = 'arm-edge'`},
		{"takeover skipping epochs", `UPDATE node_instances SET instance_id = 'instance-b', epoch = epoch + 5 WHERE node_id = 'arm-edge'`},
		{"node rename", `UPDATE node_instances SET node_id = 'other' WHERE node_id = 'arm-edge'`},
		{"delete resets the epoch", `DELETE FROM node_instances WHERE node_id = 'arm-edge'`},
		{"truncate resets every epoch", `TRUNCATE node_instances`},
	} {
		if _, err := db.ExecContext(ctx, tc.q); !isGuardRefusal(err) {
			t.Errorf("%s: err=%v, want the guard's P0001 refusal", tc.name, err)
		}
	}
	if inst, epoch, _ := rowFor(t, db, "arm-edge"); inst != holder.InstanceID || epoch != 2 {
		t.Fatalf("row=(%q,%d), want the holder at epoch 2 untouched", inst, epoch)
	}
}
