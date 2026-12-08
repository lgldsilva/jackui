package publicationintent

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/lgldsilva/jackui/internal/dbtest"
)

func stagedFixture() Intent {
	content := []byte("disposable staged content")
	digest := sha256.Sum256(content)
	return Intent{
		ID: "intent-fixture", IdempotencyKey: "request-fixture", OwnerID: 0,
		SourceNodeID: "node-stager", SourcePath: "/disposable/staging/asset.bin",
		AssetID: "asset-logical-1", AssetVersion: "local-version-1", DestinationID: "drive-library-fixture", TargetAccountID: "provider-account",
		ContentSize: int64(len(content)), DigestAlgorithm: "sha256", ContentDigest: hex.EncodeToString(digest[:]),
	}
}

func leaseFor(t *testing.T, in Intent) Lease {
	t.Helper()
	if in.Lease == nil {
		t.Fatal("intent has no active lease")
	}
	return *in.Lease
}

func TestPostgresIntentRemoteIdentityIsPostUploadAndVerificationIsExplicit(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	created, err := store.Create(ctx, stagedFixture())
	if err != nil {
		t.Fatal(err)
	}
	if created.State != Staged || created.Remote != nil || created.Verification != nil {
		t.Fatalf("staged state must not require remote identity: %+v", created)
	}
	if _, err := store.Create(ctx, stagedFixture()); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate idempotency key err=%v", err)
	}
	duplicate := stagedFixture()
	duplicate.ID = "different-intent-id"
	duplicate.IdempotencyKey = "different-key"
	if _, err := store.Create(ctx, duplicate); !errors.Is(err, ErrConflict) {
		t.Fatalf("same logical asset/version duplicate err=%v", err)
	}

	claimed, err := store.Claim(ctx, created.ID, nodeLeaseForIntent(t, store.db, created.ID), "worker-process-1", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.FencingToken != 1 || claimed.Lease == nil {
		t.Fatalf("claim=%+v", claimed)
	}
	if _, err := store.Claim(ctx, created.ID, nodeLeaseForIntent(t, store.db, created.ID), "worker-process-2", 30*time.Second); !errors.Is(err, ErrLeaseUnavailable) {
		t.Fatalf("second active claim err=%v", err)
	}
	stale := leaseFor(t, claimed)
	stale.FencingToken++
	if _, err := store.StartPublishing(ctx, stale); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("stale fencing token err=%v", err)
	}

	started, err := store.StartPublishing(ctx, leaseFor(t, claimed))
	if err != nil {
		t.Fatal(err)
	}
	if started.State != Publishing {
		t.Fatalf("start state=%s", started.State)
	}
	// Provider-assigned remote identity/checksum are recorded only after the
	// upload response. A checksum observation is not itself verification.
	remote, err := store.RecordRemoteCreated(ctx, leaseFor(t, started), RemoteObject{
		AccountID: "provider-account", ObjectID: "created-object-id",
		ChecksumAlgorithm: created.DigestAlgorithm, Checksum: created.ContentDigest,
	})
	if err != nil {
		t.Fatal(err)
	}
	if remote.State != RemoteCreated || remote.Remote == nil || remote.Remote.ObjectID != "created-object-id" || remote.Remote.Version != "" || remote.Verification != nil || remote.Remote.Checksum == "" {
		t.Fatalf("remote-created=%+v", remote)
	}
	if _, err := store.RecordVerification(ctx, leaseFor(t, remote), Verification{Method: EvidenceExactVersionFullRead, Algorithm: "sha256", Digest: created.ContentDigest}); !errors.Is(err, ErrVerificationBlocked) {
		t.Fatalf("verification without immutable version err=%v", err)
	}

	// A later account-scoped lookup may supply an immutable version, without
	// repeating the upload. A changed object id/version is rejected.
	withVersion, err := store.RecordRemoteCreated(ctx, leaseFor(t, remote), RemoteObject{
		AccountID: "provider-account", ObjectID: "created-object-id", Version: "provider-generation-9",
	})
	if err != nil {
		t.Fatal(err)
	}
	if withVersion.Remote == nil || withVersion.Remote.Checksum != created.ContentDigest {
		t.Fatalf("later identity lookup lost checksum observation: %+v", withVersion.Remote)
	}
	if _, err := store.RecordRemoteCreated(ctx, leaseFor(t, withVersion), RemoteObject{AccountID: "provider-account", ObjectID: "replacement-object", Version: "provider-generation-9"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("remote identity replacement err=%v", err)
	}
	if _, err := store.RecordVerification(ctx, leaseFor(t, withVersion), Verification{Method: EvidenceExactVersionFullRead, Algorithm: "md5", Digest: "098f6bcd4621d373cade4e832627b4f6"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("different source digest algorithm err=%v", err)
	}
	verified, err := store.RecordVerification(ctx, leaseFor(t, withVersion), Verification{Method: EvidenceExactVersionFullRead, Algorithm: "sha256", Digest: created.ContentDigest})
	if err != nil {
		t.Fatal(err)
	}
	if verified.State != RemoteVerified || verified.Remote.Version != "provider-generation-9" || verified.Verification == nil || verified.Verification.Method != EvidenceExactVersionFullRead {
		t.Fatalf("verified=%+v", verified)
	}
	if _, err := os.Stat(created.SourcePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("store touched source path: %v", err)
	}
}

func verifiedVisibilityFixture(t *testing.T, store *Store) (Intent, RemoteObject, Verification) {
	t.Helper()
	ctx := context.Background()
	in, err := store.Create(ctx, stagedFixture())
	if err != nil {
		t.Fatal(err)
	}
	in, err = store.Claim(ctx, in.ID, nodeLeaseForIntent(t, store.db, in.ID), "worker-pub", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	in, err = store.StartPublishing(ctx, leaseFor(t, in))
	if err != nil {
		t.Fatal(err)
	}
	in, err = store.RecordRemoteCreated(ctx, leaseFor(t, in), RemoteObject{AccountID: "provider-account", ObjectID: "object", Version: "generation"})
	if err != nil {
		t.Fatal(err)
	}
	in, err = store.RecordVerification(ctx, leaseFor(t, in), Verification{Method: EvidenceExactVersionFullRead, Algorithm: in.DigestAlgorithm, Digest: in.ContentDigest})
	if err != nil {
		t.Fatal(err)
	}
	return in, *in.Remote, *in.Verification
}

func TestPostgresVisibilityIsPerNodeAndRequiresMatchingVersionEvidence(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in, remote, evidence := verifiedVisibilityFixture(t, store)
	bad := remote
	bad.Version = "stale-generation"
	if err := store.RecordVisibility(ctx, VisibilityObservation{IntentID: in.ID, NodeID: "edge-a", Status: VisibilityVisible, Remote: &bad, Evidence: &evidence, ObservationSeq: 1, ObservedAt: time.Now()}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("stale version visibility err=%v", err)
	}
	for _, node := range []string{"edge-a", "primary"} {
		if err := store.RecordVisibility(ctx, VisibilityObservation{IntentID: in.ID, NodeID: node, Status: VisibilityVisible, Remote: &remote, Evidence: &evidence, ObservationSeq: 1, ObservedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.RecordVisibility(ctx, VisibilityObservation{IntentID: in.ID, NodeID: "edge-b", Status: VisibilityUnavailable, ObservationSeq: 1, ObservedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	observed, err := store.Visibilities(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(observed) != 3 {
		t.Fatalf("visibility rows=%d, want 3: %+v", len(observed), observed)
	}
	if observed[0].NodeID != "edge-a" || observed[0].Status != VisibilityVisible || observed[1].NodeID != "edge-b" || observed[1].Status != VisibilityUnavailable || observed[2].NodeID != "primary" || observed[0].ObservationSeq != 1 {
		t.Fatalf("per-node observations=%+v", observed)
	}
	current, err := store.Get(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.State != RemoteVerified {
		t.Fatalf("per-node visibility must not collapse into intent state: %s", current.State)
	}
}

// Ordering relies on the node-supplied sequence only: a late-delivered older
// observation loses even without a trustworthy timestamp, a missing sequence
// or timestamp is rejected instead of falling back to receipt time, and a node
// whose clock runs ahead can neither overwrite newer observations nor block
// valid updates.
func TestPostgresVisibilityOrdersByNodeSequenceNotClock(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in, _, _ := verifiedVisibilityFixture(t, store)
	observe := func(node, status string, seq int64, at time.Time) error {
		return store.RecordVisibility(ctx, VisibilityObservation{IntentID: in.ID, NodeID: node, Status: status, ObservationSeq: seq, ObservedAt: at})
	}
	base := time.Now().UTC().Truncate(time.Microsecond)
	if err := observe("edge-a", VisibilityStale, 7, base); err != nil {
		t.Fatal(err)
	}
	// Inverted arrival: an older observation delivered later is dropped.
	if err := observe("edge-a", VisibilityUnavailable, 4, base.Add(time.Hour)); !errors.Is(err, ErrConflict) {
		t.Fatalf("late older observation accepted: %v", err)
	}
	// Skewed clock: a far-future timestamp with an older sequence loses; an
	// older timestamp with a newer sequence wins.
	if err := observe("edge-b", VisibilityUnavailable, 9, base.Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := observe("edge-b", VisibilityStale, 10, base.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := observe("edge-b", VisibilityStale, 3, base.Add(72*time.Hour)); !errors.Is(err, ErrConflict) {
		t.Fatalf("fast clock overwrote a newer sequence: %v", err)
	}
	// Missing values fail closed; nothing is substituted with receipt time.
	for name, obs := range map[string]VisibilityObservation{
		"zero sequence":     {IntentID: in.ID, NodeID: "edge-c", Status: VisibilityStale, ObservedAt: base},
		"zero timestamp":    {IntentID: in.ID, NodeID: "edge-c", Status: VisibilityStale, ObservationSeq: 1},
		"negative sequence": {IntentID: in.ID, NodeID: "edge-c", Status: VisibilityStale, ObservationSeq: -1, ObservedAt: base},
	} {
		if err := store.RecordVisibility(ctx, obs); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s err=%v", name, err)
		}
	}
	observed, err := store.Visibilities(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	byNode := map[string]VisibilityObservation{}
	for _, o := range observed {
		byNode[o.NodeID] = o
	}
	if len(observed) != 2 {
		t.Fatalf("rejected observations were persisted: %+v", observed)
	}
	if byNode["edge-a"].Status != VisibilityStale || byNode["edge-a"].ObservationSeq != 7 {
		t.Fatalf("edge-a=%+v", byNode["edge-a"])
	}
	if byNode["edge-b"].Status != VisibilityStale || byNode["edge-b"].ObservationSeq != 10 || !byNode["edge-b"].ObservedAt.Equal(base.Add(-time.Hour)) {
		t.Fatalf("edge-b=%+v", byNode["edge-b"])
	}
}

// The lease expiry check must use the clock current AFTER the row lock is
// acquired. A commit that starts while the lease is valid, waits for a lock
// held past the expiry, and then writes would otherwise extend a dead lease's
// authority. now() is frozen at statement start; clock_timestamp() is not.
func TestPostgresLeaseExpiryIsEvaluatedAfterLockWait(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for name, attempt := range map[string]func(lease Lease) error{
		"leased update": func(lease Lease) error {
			_, err := store.RecordRemoteCreated(ctx, lease, RemoteObject{AccountID: "provider-account", ObjectID: "late-object"})
			return err
		},
		"renew": func(lease Lease) error {
			_, err := store.Renew(ctx, lease, time.Minute)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			fixture := stagedFixture()
			fixture.ID, fixture.IdempotencyKey, fixture.AssetID = "lock-wait-"+name, "lock-wait-key-"+name, "lock-wait-asset-"+name
			in, err := store.Create(ctx, fixture)
			if err != nil {
				t.Fatal(err)
			}
			claimed, err := store.Claim(ctx, in.ID, nodeLeaseForIntent(t, store.db, in.ID), "worker-waiting", time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			started, err := store.StartPublishing(ctx, leaseFor(t, claimed))
			if err != nil {
				t.Fatal(err)
			}
			claimed, lease := started, leaseFor(t, started)
			holder, err := db.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Close()
			// Hold the intent row lock, then expire the lease from inside the
			// lock so the waiter only observes the expiry after it acquires it.
			if _, err := holder.ExecContext(ctx, `BEGIN`); err != nil {
				t.Fatal(err)
			}
			defer func() { _, _ = holder.ExecContext(ctx, `ROLLBACK`) }()
			if _, err := holder.ExecContext(ctx, `SELECT 1 FROM publication_intents WHERE id=$1 FOR UPDATE`, in.ID); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- attempt(lease) }()
			// Wait until the waiter is blocked on the row lock.
			var waiting int
			deadline := time.Now().Add(10 * time.Second)
			for waiting == 0 && time.Now().Before(deadline) {
				if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pg_stat_activity WHERE wait_event_type='Lock' AND query ILIKE '%publication_intents%'`).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				if waiting == 0 {
					time.Sleep(20 * time.Millisecond)
				}
			}
			if waiting == 0 {
				t.Fatal("commit never waited on the row lock")
			}
			if _, err := holder.ExecContext(ctx, `UPDATE publication_intents SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, in.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := holder.ExecContext(ctx, `COMMIT`); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if !errors.Is(err, ErrLeaseLost) {
					t.Fatalf("commit after lock wait past expiry err=%v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("commit did not return")
			}
			after, err := store.Get(ctx, in.ID)
			if err != nil {
				t.Fatal(err)
			}
			_ = claimed
			if after.Revision != lease.Revision || after.Remote != nil || after.Lease == nil || after.Lease.WorkerID != "worker-waiting" {
				t.Fatalf("expired lease wrote: %+v", after)
			}
		})
	}
}

func TestPostgresLeaseExpiryFencesOldWorkerAndRenewsWithCAS(t *testing.T) {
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
	first, err := store.Claim(ctx, in.ID, nodeLeaseForIntent(t, store.db, in.ID), "worker-old", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	oldLease := leaseFor(t, first)
	renewed, err := store.Renew(ctx, oldLease, 2*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if renewed.Revision != oldLease.Revision+1 || renewed.FencingToken != oldLease.FencingToken {
		t.Fatalf("renewed lease=%+v old=%+v", renewed, oldLease)
	}
	if _, err := store.StartPublishing(ctx, oldLease); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("pre-renew lease err=%v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE publication_intents SET lease_expires_at=now()-interval '1 second' WHERE id=$1`, in.ID); err != nil {
		t.Fatal(err)
	}
	second, err := store.Claim(ctx, in.ID, nodeLeaseForIntent(t, store.db, in.ID), "worker-new", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if second.FencingToken != oldLease.FencingToken+1 {
		t.Fatalf("new fence=%d old=%d", second.FencingToken, oldLease.FencingToken)
	}
	if _, err := store.StartPublishing(ctx, oldLease); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("expired owner's commit err=%v", err)
	}
	started, err := store.StartPublishing(ctx, leaseFor(t, second))
	if err != nil {
		t.Fatal(err)
	}
	if started.State != Publishing {
		t.Fatalf("state=%s", started.State)
	}
}

func TestPostgresClaimIsExclusiveAcrossProcesses(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	ctx := context.Background()
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := store.Create(ctx, stagedFixture())
	if err != nil {
		t.Fatal(err)
	}
	var schema string
	if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(os.Getenv("JACKUI_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema+",public")
	u.RawQuery = q.Encode()
	barrier := filepath.Join(t.TempDir(), "start")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	type child struct {
		cmd    *exec.Cmd
		output strings.Builder
	}
	children := make([]child, 2)
	for i := range children {
		children[i].cmd = exec.Command(binary, "-test.run=^TestPostgresClaimChild$")
		children[i].cmd.Env = append(os.Environ(), "PUBLICATION_INTENT_CHILD=1", "PUBLICATION_INTENT_DSN="+u.String(), "PUBLICATION_INTENT_ID="+created.ID, "PUBLICATION_INTENT_WORKER=worker-process-"+string(rune('a'+i)), "PUBLICATION_INTENT_BARRIER="+barrier)
		children[i].cmd.Env = append(children[i].cmd.Env, nodeLeaseEnv(nodeLeaseForIntent(t, db, created.ID))...)
		children[i].cmd.Stdout = &children[i].output
		children[i].cmd.Stderr = &children[i].output
		if err := children[i].cmd.Start(); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(barrier, []byte("go"), 0600); err != nil {
		t.Fatal(err)
	}
	wins, conflicts := 0, 0
	for i := range children {
		if err := children[i].cmd.Wait(); err != nil {
			t.Fatalf("child: %v: %s", err, children[i].output.String())
		}
		switch {
		case strings.Contains(children[i].output.String(), "claim-won"):
			wins++
		case strings.Contains(children[i].output.String(), "claim-conflict"):
			conflicts++
		default:
			t.Fatalf("child missing outcome: %s", children[i].output.String())
		}
	}
	if wins != 1 || conflicts != 1 {
		t.Fatalf("claim race wins=%d conflicts=%d", wins, conflicts)
	}
	got, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.FencingToken != 1 || got.Lease == nil {
		t.Fatalf("persisted claim=%+v", got)
	}
}

func TestPostgresClaimChild(t *testing.T) {
	if os.Getenv("PUBLICATION_INTENT_CHILD") != "1" {
		return
	}
	deadline := time.Now().Add(15 * time.Second)
	barrier := os.Getenv("PUBLICATION_INTENT_BARRIER")
	for {
		if _, err := os.Stat(barrier); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("claim barrier timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
	db, err := sql.Open("pgx", os.Getenv("PUBLICATION_INTENT_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Claim(context.Background(), os.Getenv("PUBLICATION_INTENT_ID"), nodeLeaseFromEnv(t), os.Getenv("PUBLICATION_INTENT_WORKER"), time.Minute)
	switch {
	case err == nil:
		_, _ = os.Stdout.WriteString("claim-won")
	case errors.Is(err, ErrLeaseUnavailable):
		_, _ = os.Stdout.WriteString("claim-conflict")
	default:
		t.Fatalf("Claim error: %v", err)
	}
}

func TestPostgresUserDeletionPreservesPublicationJournal(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	ctx := context.Background()
	const ownerID = 818181
	if _, err := db.ExecContext(ctx, `INSERT INTO users(id,username,password_hash,role,status,email_verified) VALUES($1,'publication-delete-fixture','','user','active',1)`, ownerID); err != nil {
		t.Fatal(err)
	}
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	in := stagedFixture()
	in.ID = "intent-user-deletion"
	in.IdempotencyKey = "user-delete-key"
	in.AssetID = "user-delete-asset"
	in.OwnerID = ownerID
	created, err := store.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM users WHERE id=$1`, ownerID); err != nil {
		t.Fatalf("user deletion blocked by publication journal: %v", err)
	}
	got, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.OwnerID != ownerID {
		t.Fatalf("audit principal changed: %d", got.OwnerID)
	}
}

func TestPostgresLegacyTablesRemainSeparateAndBadInputFailsClosed(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var downloads, transfers, journal, visibility bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass('downloads') IS NOT NULL,to_regclass('pending_transfers') IS NOT NULL,to_regclass('publication_intents') IS NOT NULL,to_regclass('publication_visibility') IS NOT NULL`).Scan(&downloads, &transfers, &journal, &visibility); err != nil {
		t.Fatal(err)
	}
	if !downloads || !transfers || !journal || !visibility {
		t.Fatalf("legacy/new tables: %t %t %t %t", downloads, transfers, journal, visibility)
	}
	invalid := stagedFixture()
	invalid.DigestAlgorithm = "sha256"
	invalid.ContentDigest = "not-a-digest"
	if _, err := store.Create(ctx, invalid); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid digest err=%v", err)
	}
	md5Intent := stagedFixture()
	md5Intent.DigestAlgorithm = "md5"
	md5Intent.ContentDigest = "098f6bcd4621d373cade4e832627b4f6"
	md5Intent.ID = "md5-intent"
	md5Intent.IdempotencyKey = "md5-key"
	md5Intent.AssetID = "md5-asset"
	if _, err := store.Create(ctx, md5Intent); err != nil {
		t.Fatalf("explicit md5 digest should be representable, err=%v", err)
	}
	if _, err := store.Claim(ctx, md5Intent.ID, nodeLeaseForIntent(t, store.db, md5Intent.ID), "worker", 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("zero lease duration err=%v", err)
	}
}
