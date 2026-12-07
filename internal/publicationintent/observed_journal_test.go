package publicationintent

// Tests for the OBSERVED-DIGEST JOURNAL (migration 0015): the durable,
// append-only journal of ObservedPass evidence, written only under the
// intent's live lease in a CAS transaction and bound to the intent's
// JOURNALED DRIVE REVISION (publication_drive_uploads). These tests run
// against the disposable PostgreSQL database (dbtest) and prove:
//
//   - only a COMPLETE pass, bound to the leased intent (id, owner, state)
//     and a Drive revision actually journaled for that intent's identity
//     (account, destination, idempotency key, file id, revision), is
//     journaled;
//   - the journal is append-only IN SQL: a trigger refuses UPDATE and
//     DELETE (TRUNCATE is deliberately allowed — see the migration); an
//     identical pass is an idempotent re-record, a
//     different digest for the same attempt is a conflict, every attempt
//     keeps its own row and Latest resolves to the highest attempt;
//   - a stale fencing token, a stale revision, an expired lease (including
//     one that expires while the commit waits on the row lock), a released
//     lease and a superseded pre-renew lease write NOTHING;
//   - failed transactions leave no partial journal row;
//   - a pass rejected before the transaction NEVER opens one;
//   - the legacy publication contract (0012–0014) survives the upgrade;
//   - claiming and journaling race safely across OS processes.

import (
	"context"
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

const (
	journalAccount  = "provider-account"
	journalRevision = "rev-fixture"
)

// journalObjectFor derives the intent's Drive file id. Migration 0014 makes
// (account_id, drive_file_id) unique, so every intent's fixture row uses its
// own object id.
func journalObjectFor(in Intent) string { return "obj-" + in.ID }

func journalFixtureIntent(t *testing.T, store *Store, id string) Intent {
	t.Helper()
	fixture := stagedFixture()
	fixture.ID = id
	fixture.IdempotencyKey = "key-" + id
	fixture.AssetID = "asset-" + id
	fixture.OwnerID = fixtureOwner
	in, err := store.Create(context.Background(), fixture)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

// journalDriveRow inserts the Drive upload journal row (0013) that binds the
// intent's identity to the journaled revision: exactly what the Drive
// SQLStateStore writes after an upload response — keyed by the CANONICAL
// provider operation key (providerOperationKey), the key the executor passes
// to Upload and the idempotency lookup.
func journalDriveRow(t *testing.T, db *sql.DB, in Intent, account, object, revision string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), `INSERT INTO publication_drive_uploads
	 (account_id, destination_id, idempotency_key, drive_file_id, drive_folder_id, revision_id)
	 VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (account_id, destination_id, idempotency_key) DO UPDATE SET revision_id=EXCLUDED.revision_id`,
		account, in.DestinationID, providerOperationKey(in), object, "folder-fixture", revision); err != nil {
		t.Fatal(err)
	}
}

// journalClaim drives the intent into remote_created under a live lease and
// journals the fixture Drive revision, returning the CURRENT lease.
func journalClaim(t *testing.T, store *Store, db *sql.DB, in Intent) Lease {
	t.Helper()
	ctx := context.Background()
	claimed, err := store.Claim(ctx, in.ID, nodeLeaseForIntent(t, store.db, in.ID), "worker-journal", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	started := claimed
	current, err := store.Get(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.State == Staged {
		started, err = store.StartPublishing(ctx, leaseFor(t, claimed))
		if err != nil {
			t.Fatal(err)
		}
	}
	journalDriveRow(t, db, in, journalAccount, journalObjectFor(in), journalRevision)
	created, err := store.RecordRemoteCreated(ctx, leaseFor(t, started), RemoteObject{AccountID: journalAccount, ObjectID: journalObjectFor(in), Version: journalRevision})
	if err != nil {
		t.Fatal(err)
	}
	return leaseFor(t, created)
}

// remoteFor is the remote reference the upload returned for the intent and
// the caller submits with the pass: it must match the journaled Drive
// revision exactly.
func remoteFor(in Intent) RemoteObject {
	return RemoteObject{AccountID: journalAccount, ObjectID: journalObjectFor(in), Version: journalRevision}
}

// journalFixturePass builds a complete torrent_v1_pieces pass the way only
// ObservePass/UploadObserved can: through the package constructor, over the
// shared fixture origin, with a fresh valid SHA-256.
func journalFixturePass(intentID string, size int64, attempt int, seed byte) ObservedPass {
	digest := make([]byte, 32)
	for i := range digest {
		digest[i] = seed + byte(i)
	}
	req := provenFixtureRequest(size)
	req.OwnerID = fixtureOwner
	req.IntentID = intentID
	return newPass(req, size, hex.EncodeToString(digest), attempt)
}

// journalPassWithOwner builds a pass naming a DIFFERENT owner than the
// fixture intent's: the shape UploadObserved would produce for a caller that
// declares someone else's intent.
func journalPassWithOwner(intentID string, owner int64, size int64, attempt int) ObservedPass {
	digest := make([]byte, 32)
	for i := range digest {
		digest[i] = byte(0x70 + i)
	}
	req := provenFixtureRequest(size)
	req.OwnerID = owner
	req.IntentID = intentID
	return newPass(req, size, hex.EncodeToString(digest), attempt)
}

func journalRows(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM publication_observed_digests`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPostgresObservedDigestJournalRecordsCompletePassUnderLease(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	intents, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := journalFixtureIntent(t, intents, "intent-journal-1")
	lease := journalClaim(t, intents, db, in)
	const size = int64(4096)
	pass := journalFixturePass(in.ID, size, 1, 0x10)

	created, next, err := journal.Record(ctx, lease, pass, remoteFor(in))
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("first record must create the row")
	}
	if next.Revision != lease.Revision+1 || next.FencingToken != lease.FencingToken || next.WorkerID != lease.WorkerID {
		t.Fatalf("record must advance the revision and return the current lease: %+v", next)
	}
	lease = next
	got, found, err := journal.Latest(ctx, in.ID, pass.Origin())
	if err != nil || !found {
		t.Fatalf("latest err=%v found=%v", err, found)
	}
	if got.Pass.SHA256() != pass.SHA256() || got.Pass.Attempt() != 1 || got.Pass.Mode() != EvidenceTorrentV1Pieces ||
		got.Pass.Algorithm() != EvidenceAlgorithmSHA256 || got.Pass.OwnerID() != fixtureOwner || got.Pass.IntentID() != in.ID ||
		got.Pass.Origin() != pass.Origin() || got.Pass.Size() != size || !got.Pass.Complete() {
		t.Fatalf("durable pass mismatch: %+v", got.Pass)
	}
	if got.DestinationID != in.DestinationID || got.IdempotencyKey != in.IdempotencyKey || got.DriveRevisionID != journalRevision {
		t.Fatalf("durable journal identity mismatch: %+v", got)
	}
	rows, err := journal.ForIntent(ctx, in.ID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("forIntent err=%v rows=%d", err, len(rows))
	}

	// The journal is append-only: re-recording the IDENTICAL pass is an
	// idempotent no-op, not a second row.
	again, next, err := journal.Record(ctx, lease, pass, remoteFor(in))
	if err != nil || again {
		t.Fatalf("idempotent re-record err=%v created=%v", err, again)
	}
	lease = next
	if n := journalRows(t, db); n != 1 {
		t.Fatalf("identical pass duplicated rows: %d", n)
	}

	// The same attempt with a DIFFERENT digest is a conflict: a journaled
	// pass is immutable.
	conflicting := journalFixturePass(in.ID, size, 1, 0x20)
	if _, _, err := journal.Record(ctx, lease, conflicting, remoteFor(in)); !errors.Is(err, ErrConflict) {
		t.Fatalf("mutated same-attempt digest err=%v", err)
	}
	got, _, err = journal.Latest(ctx, in.ID, pass.Origin())
	if err != nil || got.Pass.SHA256() != pass.SHA256() {
		t.Fatalf("conflict mutated the journal: got=%v err=%v", got.Pass.SHA256(), err)
	}
}

func TestPostgresObservedDigestJournalKeepsEveryAttemptAndLatestWins(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	intents, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := journalFixtureIntent(t, intents, "intent-journal-2")
	lease := journalClaim(t, intents, db, in)
	const size = int64(512)

	// Attempt 0 is the observation pass (sent nothing); attempts 1..n are
	// upload passes. Every complete attempt keeps its own row.
	if _, next, err := journal.Record(ctx, lease, journalFixturePass(in.ID, size, 2, 0x30), remoteFor(in)); err != nil {
		t.Fatal(err)
	} else {
		lease = next
	}
	if _, next, err := journal.Record(ctx, lease, journalFixturePass(in.ID, size, 0, 0x40), remoteFor(in)); err != nil {
		t.Fatal(err)
	} else {
		lease = next
	}
	if _, _, err := journal.Record(ctx, lease, journalFixturePass(in.ID, size, 1, 0x50), remoteFor(in)); err != nil {
		t.Fatal(err)
	}
	rows, err := journal.ForIntent(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("expected one row per attempt, got %d", len(rows))
	}
	for i, want := range []int{0, 1, 2} {
		if rows[i].Pass.Attempt() != want {
			t.Fatalf("row %d has attempt %d, want %d", i, rows[i].Pass.Attempt(), want)
		}
	}
	got, found, err := journal.Latest(ctx, in.ID, fixtureOrigin(size))
	if err != nil || !found {
		t.Fatalf("latest err=%v found=%v", err, found)
	}
	if got.Pass.Attempt() != 2 {
		t.Fatalf("latest must resolve to the highest attempt, got %d", got.Pass.Attempt())
	}
	if _, found, _ := journal.Latest(ctx, in.ID, fixtureOrigin(size+1)); found {
		t.Fatal("a different origin must not resolve to this journal")
	}
}

func TestPostgresObservedDigestJournalRejectsStaleLeasesAndForeignEvidence(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	intents, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := journalFixtureIntent(t, intents, "intent-journal-3")
	lease := journalClaim(t, intents, db, in)
	const size = int64(256)

	if _, _, err := journal.Record(ctx, lease, journalFixturePass("other-intent", size, 1, 0x10), remoteFor(in)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("pass for another intent err=%v", err)
	}
	// Owner mismatch: the pass names an owner that is not the intent's.
	misowned := journalPassWithOwner(in.ID, fixtureOwner+1, size, 1)
	if _, _, err := journal.Record(ctx, lease, misowned, remoteFor(in)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("foreign owner err=%v", err)
	}
	// Incomplete evidence never persists.
	if _, _, err := journal.Record(ctx, lease, ObservedPass{}, remoteFor(in)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty pass err=%v", err)
	}
	// Unknown intent.
	ghost := lease
	ghost.IntentID = "intent-that-does-not-exist"
	if _, _, err := journal.Record(ctx, ghost, journalFixturePass(ghost.IntentID, size, 1, 0x10), remoteFor(in)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown intent err=%v", err)
	}
	if n := journalRows(t, db); n != 0 {
		t.Fatalf("rejected evidence wrote rows: %d", n)
	}
}

func TestPostgresObservedDigestJournalRejectsWrongIntentState(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	intents, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const size = int64(320)

	// staged: nothing published yet, no journaled revision to bind to.
	staged := journalFixtureIntent(t, intents, "intent-journal-state-staged")
	claimed, err := intents.Claim(ctx, staged.ID, nodeLeaseForIntent(t, intents.db, staged.ID), "worker-state", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := journal.Record(ctx, leaseFor(t, claimed), journalFixturePass(staged.ID, size, 1, 0x10), remoteFor(staged)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("staged intent accepted journaling: err=%v", err)
	}
	if n := journalRows(t, db); n != 0 {
		t.Fatalf("staged intent wrote rows: %d", n)
	}

	// remote_verified: verification already consumed the manifest digest; the
	// evidence window is closed.
	verified := journalFixtureIntent(t, intents, "intent-journal-state-verified")
	lease := journalClaim(t, intents, db, verified)
	if _, err := intents.RecordVerification(ctx, lease, Verification{Method: EvidenceExactVersionFullRead, Algorithm: "sha256", Digest: strings.Repeat("99", 32)}); err == nil {
		t.Fatal("verification against the wrong digest must fail")
	}
	verifiedIntent, err := intents.RecordVerification(ctx, lease, Verification{Method: EvidenceExactVersionFullRead, Algorithm: "sha256", Digest: verified.ContentDigest})
	if err != nil {
		t.Fatal(err)
	}
	lease = leaseFor(t, verifiedIntent)
	if _, _, err := journal.Record(ctx, lease, journalFixturePass(verified.ID, size, 1, 0x10), remoteFor(verified)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("remote_verified intent accepted journaling: err=%v", err)
	}

	// failed: a failed intent journals nothing, even under its lease.
	failed := journalFixtureIntent(t, intents, "intent-journal-state-failed")
	fclaim, err := intents.Claim(ctx, failed.ID, nodeLeaseForIntent(t, intents.db, failed.ID), "worker-state", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	failedIntent, err := intents.Fail(ctx, leaseFor(t, fclaim), "disposable failure")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := journal.Record(ctx, leaseFor(t, failedIntent), journalFixturePass(failed.ID, size, 1, 0x10), remoteFor(failed)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("failed intent accepted journaling: err=%v", err)
	}
	if n := journalRows(t, db); n != 0 {
		t.Fatalf("wrong-state intents wrote rows: %d", n)
	}
}

func TestPostgresObservedDigestJournalRejectsDivergentDriveIdentity(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	intents, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := journalFixtureIntent(t, intents, "intent-journal-drive-id")
	lease := journalClaim(t, intents, db, in)
	const size = int64(128)
	pass := journalFixturePass(in.ID, size, 1, 0x10)

	// A pass without a remote revision is refused BEFORE the transaction.
	if _, _, err := journal.Record(ctx, lease, pass, RemoteObject{AccountID: journalAccount, ObjectID: journalObjectFor(in)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing revision err=%v", err)
	}
	// Divergent account: not the intent's target account.
	if _, _, err := journal.Record(ctx, lease, pass, RemoteObject{AccountID: "other-account", ObjectID: journalObjectFor(in), Version: journalRevision}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("foreign account err=%v", err)
	}
	// No journaled revision for (account, destination, idempotency, file):
	// the claimed identity does not exist.
	noRow := journalFixtureIntent(t, intents, "intent-journal-drive-id-norow")
	norowLease := journalClaim(t, intents, db, noRow)
	if _, _, err := journal.Record(ctx, norowLease, journalFixturePass(noRow.ID, size, 1, 0x10),
		RemoteObject{AccountID: journalAccount, ObjectID: "obj-never-journaled", Version: journalRevision}); !errors.Is(err, ErrConflict) {
		t.Fatalf("unjournaled identity err=%v", err)
	}
	// The journaled revision exists but the pass names ANOTHER revision.
	if _, _, err := journal.Record(ctx, lease, pass, RemoteObject{AccountID: journalAccount, ObjectID: journalObjectFor(in), Version: "rev-someone-else"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("divergent revision err=%v", err)
	}
	if n := journalRows(t, db); n != 0 {
		t.Fatalf("divergent identities wrote rows: %d", n)
	}
	// The exact journaled revision is accepted.
	if _, next, err := journal.Record(ctx, lease, pass, remoteFor(in)); err != nil {
		t.Fatal(err)
	} else {
		lease = next
	}
	// After the row exists, a second attempt keeps its own row and the
	// journaled identity is exactly the intent's and revision's.
	if _, next, err := journal.Record(ctx, lease, journalFixturePass(in.ID, size, 2, 0x30), remoteFor(in)); err != nil {
		t.Fatal(err)
	} else {
		lease = next
	}
	rows := journalRowsFor(t, db, in.ID)
	if len(rows) != 2 {
		t.Fatalf("expected two journaled attempts, got %d", len(rows))
	}
	for _, row := range rows {
		if row.DestinationID != in.DestinationID || row.IdempotencyKey != in.IdempotencyKey || row.DriveRevisionID != journalRevision {
			t.Fatalf("journaled identity diverged: %+v", row)
		}
	}
}

func TestPostgresObservedDigestJournalRejectsLostLeases(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	intents, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := journalFixtureIntent(t, intents, "intent-journal-3b")
	lease := journalClaim(t, intents, db, in)
	const size = int64(256)

	// Stale fencing token.
	stale := lease
	stale.FencingToken++
	if _, _, err := journal.Record(ctx, stale, journalFixturePass(in.ID, size, 1, 0x10), remoteFor(in)); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("stale token err=%v", err)
	}
	// Stale revision.
	staleRev := lease
	staleRev.Revision++
	if _, _, err := journal.Record(ctx, staleRev, journalFixturePass(in.ID, size, 1, 0x10), remoteFor(in)); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("stale revision err=%v", err)
	}
	// Released lease.
	if err := intents.Release(ctx, lease); err != nil {
		t.Fatal(err)
	}
	if _, _, err := journal.Record(ctx, lease, journalFixturePass(in.ID, size, 1, 0x10), remoteFor(in)); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("released lease err=%v", err)
	}
	if n := journalRows(t, db); n != 0 {
		t.Fatalf("rejected evidence wrote rows: %d", n)
	}

	// Renewal MOVES the revision: the pre-renew lease must not journal as if
	// it were current.
	renewed, err := intents.Claim(ctx, in.ID, nodeLeaseForIntent(t, intents.db, in.ID), "worker-journal", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	oldLease := leaseFor(t, renewed)
	renewedLease, err := intents.Renew(ctx, oldLease, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if renewedLease.Revision != oldLease.Revision+1 {
		t.Fatalf("renew did not advance the revision: %d -> %d", oldLease.Revision, renewedLease.Revision)
	}
	if _, _, err := journal.Record(ctx, oldLease, journalFixturePass(in.ID, size, 1, 0x10), remoteFor(in)); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("pre-renew lease accepted: err=%v", err)
	}
	if n := journalRows(t, db); n != 0 {
		t.Fatalf("pre-renew lease wrote rows: %d", n)
	}

	// Expired lease: recording with the now-expired lease is refused...
	time.Sleep(1100 * time.Millisecond)
	if _, _, err := journal.Record(ctx, renewedLease, journalFixturePass(in.ID, size, 1, 0x10), remoteFor(in)); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("expired lease err=%v", err)
	}
	if n := journalRows(t, db); n != 0 {
		t.Fatalf("rejected evidence wrote rows: %d", n)
	}
	// ...but a fresh claim recovers and the evidence is then journaled.
	fresh := journalClaim(t, intents, db, in)
	if _, _, err := journal.Record(ctx, fresh, journalFixturePass(in.ID, size, 1, 0x10), remoteFor(in)); err != nil {
		t.Fatal(err)
	}
	if n := journalRows(t, db); n != 1 {
		t.Fatalf("fresh lease could not record: %d", n)
	}
}

func TestPostgresObservedDigestJournalCASAfterLockWaitPastExpiry(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	intents, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := journalFixtureIntent(t, intents, "intent-journal-4")
	claimed, err := intents.Claim(ctx, in.ID, nodeLeaseForIntent(t, intents.db, in.ID), "worker-lock-wait", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	started, err := intents.StartPublishing(ctx, leaseFor(t, claimed))
	if err != nil {
		t.Fatal(err)
	}
	journalDriveRow(t, db, in, journalAccount, journalObjectFor(in), journalRevision)
	created, err := intents.RecordRemoteCreated(ctx, leaseFor(t, started), RemoteObject{AccountID: journalAccount, ObjectID: journalObjectFor(in), Version: journalRevision})
	if err != nil {
		t.Fatal(err)
	}
	lease := leaseFor(t, created)
	holder, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	if _, err := holder.ExecContext(ctx, `BEGIN`); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = holder.ExecContext(ctx, `ROLLBACK`) }()
	if _, err := holder.ExecContext(ctx, `SELECT 1 FROM publication_intents WHERE id=$1 FOR UPDATE`, in.ID); err != nil {
		t.Fatal(err)
	}
	const size = int64(128)
	done := make(chan error, 1)
	go func() {
		_, _, err := journal.Record(ctx, lease, journalFixturePass(in.ID, size, 1, 0x10), remoteFor(in))
		done <- err
	}()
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
		t.Fatal("record never waited on the row lock")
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
			t.Fatalf("record after lock wait past expiry err=%v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("record did not return")
	}
	// Rollback without partial record: the failed transaction must have left
	// NO journal row, and a competing worker journals cleanly afterwards.
	if n := journalRows(t, db); n != 0 {
		t.Fatalf("an expired lease left %d partial journal rows", n)
	}
	after, err := intents.Get(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Revision != lease.Revision {
		t.Fatalf("an expired lease moved the intent revision: %d", after.Revision)
	}
	other := journalClaim(t, intents, db, in)
	if _, _, err := journal.Record(ctx, other, journalFixturePass(in.ID, size, 1, 0x20), remoteFor(in)); err != nil {
		t.Fatal(err)
	}
	if n := journalRows(t, db); n != 1 {
		t.Fatalf("expected exactly one row after recovery, got %d", n)
	}
}

// TestPostgresObservedDigestIncompletePassRejectedBeforeBegin proves an
// incomplete pass NEVER opens a transaction: on a CLOSED pool an incomplete
// pass still returns ErrInvalid (validation happens before BeginTx), while a
// fully valid submission reaches the database and fails with the closed-pool
// error instead.
func TestPostgresObservedDigestIncompletePassRejectedBeforeBegin(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	intents, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	in := journalFixtureIntent(t, intents, "intent-journal-nobegin")
	lease := journalClaim(t, intents, db, in)
	closed := dbtest.NewIsolatedDB(t) // any pool; closed below
	closedStore, err := NewObservedDigestStore(closed)
	if err != nil {
		t.Fatal(err)
	}
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, _, err := closedStore.Record(ctx, lease, ObservedPass{}, RemoteObject{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("incomplete pass on a closed pool err=%v", err)
	}
	if _, _, err := closedStore.Record(ctx, lease, journalFixturePass(in.ID, 128, 1, 0x10),
		RemoteObject{AccountID: journalAccount, ObjectID: journalObjectFor(in), Version: journalRevision}); err == nil || errors.Is(err, ErrInvalid) {
		t.Fatalf("valid submission should have reached (the closed) database: %v", err)
	}
}

// TestPostgresObservedDigestSQLRefusesUpdateAndDelete proves the journal is
// append-only IN THE DATABASE, not only in the repository: a trigger refuses
// UPDATE and DELETE issued directly via SQL. TRUNCATE is deliberately NOT
// refused (see the migration comment): it is an owner-only operation the
// disposable-DB harness needs for cross-test cleanup, so the guarantee is
// row-append-only.
func TestPostgresObservedDigestSQLRefusesUpdateAndDelete(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	intents, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := journalFixtureIntent(t, intents, "intent-journal-immutable")
	lease := journalClaim(t, intents, db, in)
	const size = int64(64)
	pass := journalFixturePass(in.ID, size, 1, 0x10)
	if _, _, err := journal.Record(ctx, lease, pass, remoteFor(in)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE publication_observed_digests SET digest=$2 WHERE intent_id=$1`, in.ID, strings.Repeat("ff", 32)); err == nil {
		t.Fatal("direct UPDATE accepted: the journal is not immutable in SQL")
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM publication_observed_digests WHERE intent_id=$1`, in.ID); err == nil {
		t.Fatal("direct DELETE accepted: the journal is not immutable in SQL")
	}
	got, found, err := journal.Latest(ctx, in.ID, pass.Origin())
	if err != nil || !found || got.Pass.SHA256() != pass.SHA256() {
		t.Fatalf("journal mutated: found=%v err=%v digest=%q", found, err, got.Pass.SHA256())
	}
}

// TestPostgresObservedDigestSQLRefusesZeroOwnerAndZeroLength proves the
// schema fails closed on a zero owner and a zero-length file: owner_id and
// file_length must be strictly positive.
func TestPostgresObservedDigestSQLRefusesZeroOwnerAndZeroLength(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	intents, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := journalFixtureIntent(t, intents, "intent-journal-positive")
	// An intent with owner 0 is creatable (validInitial allows owner >= 0), so
	// the FK does not shield the owner CHECK here: only CHECK (owner_id > 0)
	// can refuse this row.
	zero := stagedFixture()
	zero.ID = "intent-journal-positive-owner0"
	zero.IdempotencyKey = "key-owner0"
	zero.AssetID = "asset-owner0"
	if _, err := intents.Create(ctx, zero); err != nil {
		t.Fatal(err)
	}
	const size = int64(64)
	digest := strings.ToLower(strings.Repeat("cd", 32))
	base := `INSERT INTO publication_observed_digests
	 (intent_id, owner_id, destination_id, idempotency_key, drive_revision_id, info_hash, file_index, file_offset, file_length, evidence_version, digest_algorithm, digest, attempt)
	 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,1,'sha256',$10,$11)`
	if _, err := db.ExecContext(ctx, base, zero.ID, 0, zero.DestinationID, zero.IdempotencyKey, journalRevision, fixtureInfoHash, 0, 0, size, digest, 1); err == nil {
		t.Fatal("owner_id=0 accepted")
	}
	if _, err := db.ExecContext(ctx, base, in.ID, in.OwnerID, in.DestinationID, in.IdempotencyKey, journalRevision, fixtureInfoHash, 0, 0, 0, digest, 1); err == nil {
		t.Fatal("file_length=0 accepted")
	}
}

// TestPostgresObservedDigestSchemaFailsClosed proves the SQL constraints
// themselves reject malformed journal rows, independent of the repository.
func TestPostgresObservedDigestSchemaFailsClosed(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	intents, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := journalFixtureIntent(t, intents, "intent-journal-5")
	const size = int64(64)
	digest := strings.ToLower(strings.Repeat("ab", 32))
	base := `INSERT INTO publication_observed_digests
	 (intent_id, owner_id, destination_id, idempotency_key, drive_revision_id, info_hash, file_index, file_offset, file_length, evidence_version, digest_algorithm, digest, attempt)
	 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`
	ok := []any{in.ID, in.OwnerID, in.DestinationID, in.IdempotencyKey, journalRevision, fixtureInfoHash, fixtureFileIndex, fixtureOffset, size, 1, "sha256", digest, 1}
	if _, err := db.ExecContext(ctx, base, ok...); err != nil {
		t.Fatalf("valid row rejected: %v", err)
	}
	bad := []struct {
		name string
		args []any
	}{
		{"uppercase digest", []any{in.ID, in.OwnerID, in.DestinationID, in.IdempotencyKey, journalRevision, fixtureInfoHash, fixtureFileIndex, fixtureOffset, size, 1, "sha256", strings.ToUpper(digest), 2}},
		{"short digest", []any{in.ID, in.OwnerID, in.DestinationID, in.IdempotencyKey, journalRevision, fixtureInfoHash, fixtureFileIndex, fixtureOffset, size, 1, "sha256", strings.Repeat("ab", 16), 3}},
		{"wrong algorithm", []any{in.ID, in.OwnerID, in.DestinationID, in.IdempotencyKey, journalRevision, fixtureInfoHash, fixtureFileIndex, fixtureOffset, size, 1, "md5", digest, 4}},
		{"uppercase info hash", []any{in.ID, in.OwnerID, in.DestinationID, in.IdempotencyKey, journalRevision, strings.ToUpper(fixtureInfoHash), fixtureFileIndex, fixtureOffset, size, 1, "sha256", digest, 5}},
		{"short info hash", []any{in.ID, in.OwnerID, in.DestinationID, in.IdempotencyKey, journalRevision, fixtureInfoHash[:39], fixtureFileIndex, fixtureOffset, size, 1, "sha256", digest, 6}},
		{"negative length", []any{in.ID, in.OwnerID, in.DestinationID, in.IdempotencyKey, journalRevision, fixtureInfoHash, fixtureFileIndex, fixtureOffset, -1, 1, "sha256", digest, 7}},
		{"negative attempt", []any{in.ID, in.OwnerID, in.DestinationID, in.IdempotencyKey, journalRevision, fixtureInfoHash, fixtureFileIndex, fixtureOffset, size, 1, "sha256", digest, -1}},
		{"negative file index", []any{in.ID, in.OwnerID, in.DestinationID, in.IdempotencyKey, journalRevision, fixtureInfoHash, -1, fixtureOffset, size, 1, "sha256", digest, 11}},
		{"negative offset", []any{in.ID, in.OwnerID, in.DestinationID, in.IdempotencyKey, journalRevision, fixtureInfoHash, fixtureFileIndex, -1, size, 1, "sha256", digest, 15}},
		{"evidence version drift", []any{in.ID, in.OwnerID, in.DestinationID, in.IdempotencyKey, journalRevision, fixtureInfoHash, fixtureFileIndex, fixtureOffset, size, 2, "sha256", digest, 12}},
		{"empty intent id", []any{"", in.OwnerID, in.DestinationID, in.IdempotencyKey, journalRevision, fixtureInfoHash, fixtureFileIndex, fixtureOffset, size, 1, "sha256", digest, 13}},
		{"empty destination", []any{in.ID, in.OwnerID, "", in.IdempotencyKey, journalRevision, fixtureInfoHash, fixtureFileIndex, fixtureOffset, size, 1, "sha256", digest, 16}},
		{"empty idempotency key", []any{in.ID, in.OwnerID, in.DestinationID, "", journalRevision, fixtureInfoHash, fixtureFileIndex, fixtureOffset, size, 1, "sha256", digest, 17}},
		{"empty drive revision", []any{in.ID, in.OwnerID, in.DestinationID, in.IdempotencyKey, "", fixtureInfoHash, fixtureFileIndex, fixtureOffset, size, 1, "sha256", digest, 18}},
	}
	for _, tc := range bad {
		_, err := db.ExecContext(ctx, base, tc.args...)
		if err == nil {
			t.Fatalf("%s: row accepted", tc.name)
		}
	}
	// The owner binding is enforced at the FK level: (intent, owner) must
	// match the intent row.
	if _, err := db.ExecContext(ctx, base, in.ID, in.OwnerID+1, in.DestinationID, in.IdempotencyKey, journalRevision, fixtureInfoHash, fixtureFileIndex, fixtureOffset, size, 1, "sha256", digest, 9); err == nil {
		t.Fatal("foreign owner binding accepted")
	}
	// Unknown intent (FK).
	if _, err := db.ExecContext(ctx, base, "no-such-intent", in.OwnerID, in.DestinationID, in.IdempotencyKey, journalRevision, fixtureInfoHash, fixtureFileIndex, fixtureOffset, size, 1, "sha256", digest, 14); err == nil {
		t.Fatal("unknown intent accepted")
	}
	// Duplicate (intent, origin, attempt).
	if _, err := db.ExecContext(ctx, base, ok...); err == nil {
		t.Fatal("duplicate attempt accepted")
	}
}

// TestPostgresObservedDigestSchema0015PreservesLegacyPublicationContract
// proves the upgrade to 0015 did not weaken the 0012–0014 contract: on the
// fully migrated schema the legacy tables keep their keys and CHECKs, and the
// schema version moved to 0015.
func TestPostgresObservedDigestSchema0015PreservesLegacyPublicationContract(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	intents, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var version int
	if err := db.QueryRowContext(ctx, `SELECT version FROM schema_migrations`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version < 15 {
		t.Fatalf("schema version %d, expected >= 15", version)
	}
	// 0012: idempotency and asset/version uniqueness still conflict.
	in := journalFixtureIntent(t, intents, "intent-journal-legacy")
	dup := in
	dup.ID = "intent-journal-legacy-dup"
	dup.IdempotencyKey = in.IdempotencyKey // same key, new id
	if _, err := intents.Create(ctx, dup); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate idempotency key after upgrade err=%v", err)
	}
	// 0012: the state/verification CHECK still fails closed.
	if _, err := db.ExecContext(ctx, `UPDATE publication_intents SET state='remote_verified' WHERE id=$1`, in.ID); err == nil {
		t.Fatal("remote_verified without verification evidence accepted after upgrade")
	}
	// 0012: visibility CHECK still fails closed.
	if _, err := db.ExecContext(ctx, `INSERT INTO publication_visibility (intent_id, node_id, status, observation_seq, observed_at)
	 VALUES ($1,'node-legacy','visible',1,now())`, "no-such-intent"); err == nil {
		t.Fatal("visible observation without evidence accepted after upgrade")
	}
	// 0013: the Drive upload journal key is still unique (keyed by the
	// canonical provider operation key).
	journalDriveRow(t, db, in, journalAccount, journalObjectFor(in), journalRevision)
	if _, err := db.ExecContext(ctx, `INSERT INTO publication_drive_uploads
	 (account_id, destination_id, idempotency_key, drive_file_id, drive_folder_id, revision_id)
	 VALUES ($1,$2,$3,'obj-other','folder', $4)`, journalAccount, in.DestinationID, providerOperationKey(in), journalRevision); err == nil {
		t.Fatal("duplicate drive upload identity accepted after upgrade")
	}
}

// TestPostgresObservedDigestJournalRaceAcrossProcesses mirrors
// TestPostgresClaimIsExclusiveAcrossProcesses for the journal: two OS
// processes race to claim the same intent and journal its evidence; exactly
// one wins the claim and the row, the other is refused.
func TestPostgresObservedDigestJournalRaceAcrossProcesses(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	intents, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := journalFixtureIntent(t, intents, "intent-journal-race")
	journalDriveRow(t, db, in, journalAccount, journalObjectFor(in), journalRevision)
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
		children[i].cmd = exec.Command(binary, "-test.run=^TestPostgresObservedDigestJournalChild$")
		children[i].cmd.Env = append(os.Environ(),
			"PUBLICATION_DIGEST_CHILD=1",
			"PUBLICATION_DIGEST_DSN="+u.String(),
			"PUBLICATION_DIGEST_ID="+in.ID,
			"PUBLICATION_DIGEST_WORKER=worker-digest-"+string(rune('a'+i)),
			"PUBLICATION_DIGEST_BARRIER="+barrier)
		children[i].cmd.Env = append(children[i].cmd.Env, nodeLeaseEnv(nodeLeaseForIntent(t, db, in.ID))...)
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
		case strings.Contains(children[i].output.String(), "digest-won"):
			wins++
		case strings.Contains(children[i].output.String(), "digest-conflict"):
			conflicts++
		default:
			t.Fatalf("child missing outcome: %s", children[i].output.String())
		}
	}
	if wins != 1 || conflicts != 1 {
		t.Fatalf("journal race wins=%d conflicts=%d", wins, conflicts)
	}
	if n := journalRows(t, db); n != 1 {
		t.Fatalf("the race wrote %d journal rows", n)
	}
	if rows := journalRowsFor(t, db, in.ID); len(rows) != 1 || rows[0].DestinationID != in.DestinationID ||
		rows[0].IdempotencyKey != in.IdempotencyKey || rows[0].DriveRevisionID != journalRevision {
		t.Fatalf("raced row identity: %+v", rows)
	}
}

func journalRowsFor(t *testing.T, db *sql.DB, intentID string) []JournaledDigest {
	t.Helper()
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := journal.ForIntent(context.Background(), intentID)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// TestPostgresObservedDigestJournalChild is the child process body of the
// race test above; it is a no-op in the parent run.
func TestPostgresObservedDigestJournalChild(t *testing.T) {
	if os.Getenv("PUBLICATION_DIGEST_CHILD") != "1" {
		return
	}
	deadline := time.Now().Add(15 * time.Second)
	barrier := os.Getenv("PUBLICATION_DIGEST_BARRIER")
	for {
		if _, err := os.Stat(barrier); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("digest barrier timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
	db, err := sql.Open("pgx", os.Getenv("PUBLICATION_DIGEST_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	intents, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	id := os.Getenv("PUBLICATION_DIGEST_ID")
	claimed, err := intents.Claim(ctx, id, nodeLeaseFromEnv(t), os.Getenv("PUBLICATION_DIGEST_WORKER"), time.Minute)
	switch {
	case errors.Is(err, ErrLeaseUnavailable):
		_, _ = os.Stdout.WriteString("digest-conflict")
		return
	case err != nil:
		t.Fatalf("Claim error: %v", err)
	}
	started, err := intents.StartPublishing(ctx, leaseFor(t, claimed))
	if err != nil {
		t.Fatalf("StartPublishing error: %v", err)
	}
	remote := RemoteObject{AccountID: journalAccount, ObjectID: journalObjectFor(Intent{ID: id}), Version: journalRevision}
	created, err := intents.RecordRemoteCreated(ctx, leaseFor(t, started), remote)
	if err != nil {
		t.Fatalf("RecordRemoteCreated error: %v", err)
	}
	if _, _, err := journal.Record(ctx, leaseFor(t, created), journalFixturePass(id, 64, 1, 0x10), remote); err != nil {
		t.Fatalf("Record error: %v", err)
	}
	_, _ = os.Stdout.WriteString("digest-won")
}

// TestPostgresObservedDigestRecordPrecheckRejectsZeroOwnerAndZeroLength
// proves Record refuses, BEFORE opening a transaction, a pass that is
// Complete() by the evidence contract but that the schema would reject
// (owner_id > 0 and file_length > 0): the caller gets ErrInvalid, not a raw
// SQLSTATE from the INSERT.
func TestPostgresObservedDigestRecordPrecheckRejectsZeroOwnerAndZeroLength(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	intents, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const size = int64(64)
	// An intent with owner 0 is creatable (validInitial allows owner >= 0),
	// so only the Record pre-check can refuse owner-0 evidence early.
	zero := stagedFixture()
	zero.ID = "intent-journal-precheck-owner0"
	zero.IdempotencyKey = "key-precheck"
	zero.AssetID = "asset-precheck"
	zero.OwnerID = 0
	if _, err := intents.Create(ctx, zero); err != nil {
		t.Fatal(err)
	}
	lease := journalClaim(t, intents, db, zero)

	ownerZero := journalPassWithOwner(zero.ID, 0, size, 1)
	if _, _, err := journal.Record(ctx, lease, ownerZero, remoteFor(zero)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("owner-0 pass opened a transaction and surfaced a raw SQL error: %v", err)
	}
	lengthZero := journalFixturePass(zero.ID, 0, 1, 0x10)
	if _, _, err := journal.Record(ctx, lease, lengthZero, remoteFor(zero)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("length-0 pass opened a transaction and surfaced a raw SQL error: %v", err)
	}
	// Nothing was written and the CAS never moved the revision.
	if n := journalRows(t, db); n != 0 {
		t.Fatalf("rejected passes wrote rows: %d", n)
	}
	after, err := intents.Get(ctx, zero.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Revision != lease.Revision {
		t.Fatalf("rejected pass moved the intent revision: %d", after.Revision)
	}

	// Closed pool proves the refusal happens BEFORE BeginTx: an invalid pass
	// answers ErrInvalid even where no database activity is possible.
	closed := dbtest.NewIsolatedDB(t)
	closedStore, err := NewObservedDigestStore(closed)
	if err != nil {
		t.Fatal(err)
	}
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := closedStore.Record(ctx, lease, ownerZero, remoteFor(zero)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("owner-0 pass reached the (closed) database: %v", err)
	}
	if _, _, err := closedStore.Record(ctx, lease, lengthZero, remoteFor(zero)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("length-0 pass reached the (closed) database: %v", err)
	}
}
