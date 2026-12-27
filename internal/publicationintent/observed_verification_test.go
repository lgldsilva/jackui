package publicationintent

// FATIA 3/3 — the DURABLE remote_created → remote_verified transition for
// torrent_v1_pieces intents (RecordObservedVerification, migration 0017)
// and the mode branch in RecordVisibility. The tests here prove:
//
//   - RecordObservedVerification closes a pieces intent FROM THE JOURNAL
//     only: the recorded verification digest is the journaled pass's digest,
//     bound to the pinned revision, with the observed_* columns set in the
//     same leased CAS that advances the revision exactly once.
//   - Refusals fail closed BEFORE or WITHOUT any durable change: a manifest
//     intent is ErrInvalid (RecordVerification owns that mode), an empty
//     journal is ErrVerificationBlocked, a digest bound to another revision,
//     a divergent verdict, or an upload-journal identity row that vanished
//     or names another object is ErrConflict (an advanced head revision on
//     the same object is NOT, at this level), a stale lease is ErrLeaseLost.
//   - Migration 0017 enforces the same floor IN SQL: the closing CHECK and
//     the pieces journal trigger refuse raw-SQL closes without observed
//     evidence, with fabricated evidence, or with evidence bound to another
//     revision; the parity CHECK refuses observed_* outside remote_verified.
//   - RecordVisibility branches by mode: a pieces intent's 'visible'
//     observation is held to the journaled OBSERVED digest — the metainfo's
//     digest in ContentDigest can never close one.
import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// seedObservedVerificationDriveRow inserts the Drive upload journal row
// (0013) the adapter writes in production — the revision the observed
// evidence is bound to. Local to this file so it cannot drift with the
// executor fixtures.
func seedObservedVerificationDriveRow(t *testing.T, db *sql.DB, in Intent, object, revision string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), `INSERT INTO publication_drive_uploads
	 (account_id, destination_id, idempotency_key, drive_file_id, drive_folder_id, revision_id)
	 VALUES ($1,$2,$3,$4,'folder-fixture',$5)
	 ON CONFLICT (account_id, destination_id, idempotency_key) DO UPDATE SET revision_id=EXCLUDED.revision_id`,
		in.TargetAccountID, in.DestinationID, providerOperationKey(in), object, revision); err != nil {
		t.Fatal(err)
	}
}

// journalObservedPass journals one complete pass for the intent under its
// live lease, returning the refreshed lease and the journaled digest.
func journalObservedPass(t *testing.T, journal *ObservedDigestStore, in Intent, lease Lease, remote RemoteObject, attempt int) (Lease, string) {
	t.Helper()
	content := bytes.Repeat([]byte{'x'}, int(in.Origin.Length))
	digest := sha256Hex(content)
	req := ObservedRequest{OwnerID: in.OwnerID, IntentID: in.ID, Origin: *in.Origin,
		AccountID: in.TargetAccountID, DestinationID: in.DestinationID, Key: providerOperationKey(in)}
	pass := newPass(req, in.Origin.Length, digest, attempt)
	created, next, err := journal.Record(context.Background(), lease, pass, remote)
	if err != nil {
		t.Fatalf("journal Record: %v", err)
	}
	if !created {
		t.Fatal("journal Record reported a duplicate for a fresh pass")
	}
	return next, digest
}

// observedVerifiedFixture drives a pieces intent to remote_verified through
// the real cycle pieces of this slice: claim → publishing → remote_created →
// journaled pass → RecordObservedVerification. Returns the store, the
// journal, the verified intent, the journaled digest and the remote identity.
func observedVerifiedFixture(t *testing.T, id string) (*Store, *ObservedDigestStore, Intent, string, RemoteObject) {
	t.Helper()
	db := dbtest.NewIsolatedDB(t)
	return verifyFixture(t, db, torrentFixture(id))
}
func verifyFixture(t *testing.T, db *sql.DB, in Intent) (*Store, *ObservedDigestStore, Intent, string, RemoteObject) {
	t.Helper()
	id := in.ID
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	created, err := store.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, created.ID, nodeLeaseForIntent(t, store.db, created.ID), "worker-obs-verify-"+id, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	started, err := store.StartPublishing(ctx, leaseFor(t, claimed))
	if err != nil {
		t.Fatal(err)
	}
	remote := RemoteObject{AccountID: created.TargetAccountID, ObjectID: "object-" + id, Version: "generation-" + id}
	atRemote, err := store.RecordRemoteCreated(ctx, leaseFor(t, started), remote)
	if err != nil {
		t.Fatal(err)
	}
	seedObservedVerificationDriveRow(t, db, atRemote, remote.ObjectID, remote.Version)
	next, digest := journalObservedPass(t, journal, created, leaseFor(t, atRemote), remote, 1)
	readback := publicationverify.Result{AccountID: created.TargetAccountID, ObjectID: remote.ObjectID, Version: remote.Version,
		Size: created.Origin.Length, SHA256: digest}
	verified, err := store.RecordObservedVerification(ctx, next, readback)
	if err != nil {
		t.Fatalf("RecordObservedVerification: %v", err)
	}
	return store, journal, verified, digest, remote
}

// The happy path: the close records the JOURNALED digest — method, algorithm
// and observed evidence — in the same lease CAS that advances the revision,
// and a re-read through Get hydrates Verification and Observed exactly.
func TestPostgresRecordObservedVerificationClosesFromJournal(t *testing.T) {
	store, _, verified, digest, remote := observedVerifiedFixture(t, "obs-verify-happy")
	ctx := context.Background()
	if verified.State != RemoteVerified {
		t.Fatalf("state=%s, want remote_verified", verified.State)
	}
	if verified.Verification == nil || verified.Verification.Method != EvidenceObservedFullReadV1 ||
		verified.Verification.Algorithm != EvidenceAlgorithmSHA256 || verified.Verification.Digest != digest {
		t.Fatalf("verification=%+v, want observed_sha256_full_read_v1/sha256/%s", verified.Verification, digest)
	}
	if verified.Observed == nil || verified.Observed.Algorithm != EvidenceAlgorithmSHA256 ||
		verified.Observed.Digest != digest || verified.Observed.DriveRevisionID != remote.Version ||
		verified.Observed.VerifiedAt.IsZero() {
		t.Fatalf("observed=%+v, want sha256/%s bound to %s", verified.Observed, digest, remote.Version)
	}
	got, err := store.Get(ctx, verified.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != RemoteVerified || got.Verification == nil || got.Observed == nil {
		t.Fatalf("re-read=%+v verification=%+v observed=%+v", got, got.Verification, got.Observed)
	}
	if got.Verification.Digest != digest || got.Observed.Digest != digest || got.Observed.DriveRevisionID != remote.Version {
		t.Fatalf("re-read digests=%s/%s rev=%s, want the journaled evidence", got.Verification.Digest, got.Observed.Digest, got.Observed.DriveRevisionID)
	}
	// The manifest digest (the metainfo's) is NOT what closed the intent:
	// the recorded verification digest must differ from ContentDigest, or the
	// journal was bypassed.
	if got.Verification.Digest == got.ContentDigest {
		t.Fatal("verification recorded the METAINFO digest; the journal was bypassed")
	}
	// The intent is terminal for this transition: a second close is ErrInvalid.
	lease := leaseFor(t, got)
	repeat := publicationverify.Result{AccountID: got.TargetAccountID, ObjectID: got.Remote.ObjectID, Version: got.Remote.Version,
		Size: verified.ContentSize, SHA256: digest}
	if _, err := store.RecordObservedVerification(ctx, lease, repeat); !errors.Is(err, ErrInvalid) {
		t.Fatalf("second close err=%v, want ErrInvalid", err)
	}
}

// The evidence is derived from the journal ONLY: nothing journaled for the
// origin means the intent cannot close — ErrVerificationBlocked, revision
// untouched, no verification or observed columns recorded.
func TestPostgresRecordObservedVerificationEmptyJournalIsBlocked(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	created, err := store.Create(ctx, torrentFixture("obs-verify-empty"))
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, created.ID, nodeLeaseForIntent(t, store.db, created.ID), "worker-obs-empty", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	started, err := store.StartPublishing(ctx, leaseFor(t, claimed))
	if err != nil {
		t.Fatal(err)
	}
	remote := RemoteObject{AccountID: created.TargetAccountID, ObjectID: "object-empty", Version: "generation-empty"}
	atRemote, err := store.RecordRemoteCreated(ctx, leaseFor(t, started), remote)
	if err != nil {
		t.Fatal(err)
	}
	seedObservedVerificationDriveRow(t, db, atRemote, remote.ObjectID, remote.Version)
	lease := leaseFor(t, atRemote)
	shaped := publicationverify.Result{AccountID: created.TargetAccountID, ObjectID: remote.ObjectID, Version: remote.Version,
		Size: created.Origin.Length, SHA256: sha256Hex(bytes.Repeat([]byte{'y'}, int(created.Origin.Length)))}
	if _, err := store.RecordObservedVerification(ctx, lease, shaped); !errors.Is(err, ErrVerificationBlocked) {
		t.Fatalf("close with an empty journal err=%v, want ErrVerificationBlocked", err)
	}
	got, err := store.Get(ctx, atRemote.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != RemoteCreated || got.Verification != nil || got.Observed != nil || got.Revision != lease.Revision {
		t.Fatalf("refused close mutated the intent: state=%s verification=%+v observed=%+v rev=%d want rev=%d",
			got.State, got.Verification, got.Observed, got.Revision, lease.Revision)
	}
}

// A journaled digest bound to a revision other than the pinned one is
// divergence: ErrConflict, never a close — the same contract
// ReadbackExpectation enforces outside a transaction.
func TestPostgresRecordObservedVerificationDivergentRevisionConflicts(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	created, err := store.Create(ctx, torrentFixture("obs-verify-divergent"))
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, created.ID, nodeLeaseForIntent(t, store.db, created.ID), "worker-obs-divergent", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	started, err := store.StartPublishing(ctx, leaseFor(t, claimed))
	if err != nil {
		t.Fatal(err)
	}
	pinned := RemoteObject{AccountID: created.TargetAccountID, ObjectID: "object-divergent", Version: "generation-pinned"}
	atRemote, err := store.RecordRemoteCreated(ctx, leaseFor(t, started), pinned)
	if err != nil {
		t.Fatal(err)
	}
	// The digest was journaled for the intent's identity but bound to ANOTHER
	// revision (a superseded upload): the Drive journal row that Record
	// requires pins that other revision.
	superseded := RemoteObject{AccountID: created.TargetAccountID, ObjectID: "object-divergent", Version: "generation-superseded"}
	seedObservedVerificationDriveRow(t, db, atRemote, superseded.ObjectID, superseded.Version)
	next, digest := journalObservedPass(t, journal, created, leaseFor(t, atRemote), superseded, 1)
	seedObservedVerificationDriveRow(t, db, atRemote, pinned.ObjectID, pinned.Version)
	matchJournal := publicationverify.Result{AccountID: created.TargetAccountID, ObjectID: superseded.ObjectID, Version: superseded.Version,
		Size: created.Origin.Length, SHA256: digest}
	if _, err := store.RecordObservedVerification(ctx, next, matchJournal); !errors.Is(err, ErrConflict) {
		t.Fatalf("close over a divergent revision err=%v, want ErrConflict", err)
	}
	got, err := store.Get(ctx, atRemote.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != RemoteCreated {
		t.Fatalf("conflicting close changed the state to %s", got.State)
	}
}

// A stale lease copy (the journal's Record already advanced the revision)
// writes nothing: ErrLeaseLost, like every other leased write.
func TestPostgresRecordObservedVerificationLostLeaseWritesNothing(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	created, err := store.Create(ctx, torrentFixture("obs-verify-lease"))
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, created.ID, nodeLeaseForIntent(t, store.db, created.ID), "worker-obs-lease", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	started, err := store.StartPublishing(ctx, leaseFor(t, claimed))
	if err != nil {
		t.Fatal(err)
	}
	remote := RemoteObject{AccountID: created.TargetAccountID, ObjectID: "object-lease", Version: "generation-lease"}
	atRemote, err := store.RecordRemoteCreated(ctx, leaseFor(t, started), remote)
	if err != nil {
		t.Fatal(err)
	}
	stale := leaseFor(t, atRemote)
	seedObservedVerificationDriveRow(t, db, atRemote, remote.ObjectID, remote.Version)
	next, digest := journalObservedPass(t, journal, created, stale, remote, 1)
	readback := publicationverify.Result{AccountID: created.TargetAccountID, ObjectID: remote.ObjectID, Version: remote.Version,
		Size: created.Origin.Length, SHA256: digest}
	// The pre-Record lease copy is stale by exactly one revision.
	if _, err := store.RecordObservedVerification(ctx, stale, readback); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("stale lease err=%v, want ErrLeaseLost", err)
	}
	// A forged fencing token is equally refused.
	forged := next
	forged.FencingToken++
	if _, err := store.RecordObservedVerification(ctx, forged, readback); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("forged token err=%v, want ErrLeaseLost", err)
	}
	// The journal survived; the correct lease closes the intent.
	verified, err := store.RecordObservedVerification(ctx, next, readback)
	if err != nil {
		t.Fatal(err)
	}
	if verified.State != RemoteVerified {
		t.Fatalf("state=%s after the refused attempts, want remote_verified", verified.State)
	}
}

// The manifest door stays closed BOTH ways: RecordVerification refuses a
// pieces intent (ErrVerificationBlocked — unchanged by this slice), and
// RecordObservedVerification refuses a manifest intent (ErrInvalid — the
// modes never fall back to each other).
func TestPostgresObservedVerificationDoorsStayModeGated(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Manifest intent at remote_created: RecordObservedVerification refuses.
	manifest, err := store.Create(ctx, stagedFixture())
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, manifest.ID, nodeLeaseForIntent(t, store.db, manifest.ID), "worker-mode-manifest", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	started, err := store.StartPublishing(ctx, leaseFor(t, claimed))
	if err != nil {
		t.Fatal(err)
	}
	atRemote, err := store.RecordRemoteCreated(ctx, leaseFor(t, started), RemoteObject{AccountID: manifest.TargetAccountID, ObjectID: "object-manifest", Version: "generation-manifest"})
	if err != nil {
		t.Fatal(err)
	}
	manifestVerdict := publicationverify.Result{AccountID: atRemote.TargetAccountID, ObjectID: atRemote.Remote.ObjectID, Version: atRemote.Remote.Version,
		Size: manifest.ContentSize, SHA256: manifest.ContentDigest}
	if _, err := store.RecordObservedVerification(ctx, leaseFor(t, atRemote), manifestVerdict); !errors.Is(err, ErrInvalid) {
		t.Fatalf("manifest intent through RecordObservedVerification err=%v, want ErrInvalid", err)
	}

	// Pieces intent at remote_created with everything journaled:
	// RecordVerification still refuses it — only the observed door closes one.
	pieces, err := store.Create(ctx, torrentFixture("obs-mode-pieces"))
	if err != nil {
		t.Fatal(err)
	}
	pClaimed, err := store.Claim(ctx, pieces.ID, nodeLeaseForIntent(t, store.db, pieces.ID), "worker-mode-pieces", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	pStarted, err := store.StartPublishing(ctx, leaseFor(t, pClaimed))
	if err != nil {
		t.Fatal(err)
	}
	pRemote := RemoteObject{AccountID: pieces.TargetAccountID, ObjectID: "object-pieces", Version: "generation-pieces"}
	pAtRemote, err := store.RecordRemoteCreated(ctx, leaseFor(t, pStarted), pRemote)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordVerification(ctx, leaseFor(t, pAtRemote), Verification{Method: EvidenceExactVersionFullRead, Algorithm: "sha256", Digest: sha256Hex([]byte("whatever the caller brings"))}); !errors.Is(err, ErrVerificationBlocked) {
		t.Fatalf("RecordVerification on a pieces intent err=%v, want ErrVerificationBlocked", err)
	}
	seedObservedVerificationDriveRow(t, db, pAtRemote, pRemote.ObjectID, pRemote.Version)
	next, digest := journalObservedPass(t, journal, pieces, leaseFor(t, pAtRemote), pRemote, 1)
	piecesReadback := publicationverify.Result{AccountID: pieces.TargetAccountID, ObjectID: pRemote.ObjectID, Version: pRemote.Version,
		Size: pieces.ContentSize, SHA256: digest}
	verified, err := store.RecordObservedVerification(ctx, next, piecesReadback)
	if err != nil {
		t.Fatal(err)
	}
	if verified.State != RemoteVerified {
		t.Fatalf("state=%s, want remote_verified", verified.State)
	}
}

// MIGRATION 0017 IN SQL: the closing CHECK and the pieces journal trigger
// refuse every raw-SQL close the repository would also refuse, independently
// of it — a writer outside the gated repository (a pre-0017 binary) cannot
// close a pieces intent without journaled observed evidence bound to the
// pinned revision, and the parity CHECK refuses observed_* outside
// remote_verified.
func TestPostgresSchema0017ObservedVerificationFailsClosed(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	created, err := store.Create(ctx, torrentFixture("schema-obs-verify"))
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, created.ID, nodeLeaseForIntent(t, store.db, created.ID), "worker-schema-obs", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	started, err := store.StartPublishing(ctx, leaseFor(t, claimed))
	if err != nil {
		t.Fatal(err)
	}
	remote := RemoteObject{AccountID: created.TargetAccountID, ObjectID: "object-schema-obs", Version: "generation-schema-obs"}
	atRemote, err := store.RecordRemoteCreated(ctx, leaseFor(t, started), remote)
	if err != nil {
		t.Fatal(err)
	}
	seedObservedVerificationDriveRow(t, db, atRemote, remote.ObjectID, remote.Version)
	next, digest := journalObservedPass(t, journal, created, leaseFor(t, atRemote), remote, 1)
	_ = next

	closes := map[string]string{
		"no observed evidence": `UPDATE publication_intents
			 SET state='remote_verified', verification_method='observed_sha256_full_read_v1',
			     verification_algorithm='sha256', verification_digest='` + digest + `', verified_at=now()
			 WHERE id='schema-obs-verify'`,
		"fabricated digest": `UPDATE publication_intents
			 SET state='remote_verified', verification_method='exact_version_full_read',
			     verification_algorithm='sha256', verification_digest='` + sha256Hex([]byte("fabricado")) + `', verified_at=now(),
			     observed_digest_algorithm='sha256', observed_digest='` + sha256Hex([]byte("fabricado")) + `',
			     observed_drive_revision_id='generation-schema-obs', observed_at=now()
			 WHERE id='schema-obs-verify'`,
		"evidence bound to another revision": `UPDATE publication_intents
			 SET state='remote_verified', verification_method='exact_version_full_read',
			     verification_algorithm='sha256', verification_digest='` + digest + `', verified_at=now(),
			     observed_digest_algorithm='sha256', observed_digest='` + digest + `',
			     observed_drive_revision_id='generation-outra', observed_at=now()
			 WHERE id='schema-obs-verify'`,
		"manifest rule": `UPDATE publication_intents
			 SET state='remote_verified', verification_method='exact_version_full_read',
			     verification_algorithm=content_digest_algorithm, verification_digest=content_digest, verified_at=now(),
			     observed_digest_algorithm='sha256', observed_digest='` + digest + `',
			     observed_drive_revision_id='generation-schema-obs', observed_at=now()
			 WHERE id='schema-obs-verify'`,
	}
	for name, stmt := range closes {
		if _, err := db.ExecContext(ctx, stmt); err == nil {
			t.Fatalf("raw SQL closed a pieces intent (%s)", name)
		}
	}

	// The parity CHECK: observed_* may only exist on a remote_verified row.
	for name, stmt := range map[string]string{
		"observed digest on a remote_created row": `UPDATE publication_intents
			 SET observed_digest_algorithm='sha256', observed_digest='` + digest + `',
			     observed_drive_revision_id='generation-schema-obs', observed_at=now()
			 WHERE id='schema-obs-verify'`,
		"observed digest without its revision": `UPDATE publication_intents
			 SET observed_digest='` + digest + `'
			 WHERE id='schema-obs-verify'`,
		"observed digest with a wrong algorithm": `UPDATE publication_intents
			 SET observed_digest_algorithm='md5', observed_digest='` + digest + `',
			     observed_drive_revision_id='generation-schema-obs', observed_at=now()
			 WHERE id='schema-obs-verify'`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err == nil {
			t.Fatalf("schema accepted %s", name)
		}
	}

	// Only the gated repository path closes the intent.
	readback := publicationverify.Result{AccountID: created.TargetAccountID, ObjectID: remote.ObjectID, Version: remote.Version,
		Size: created.Origin.Length, SHA256: digest}
	verified, err := store.RecordObservedVerification(ctx, next, readback)
	if err != nil {
		t.Fatal(err)
	}
	if verified.State != RemoteVerified || verified.Observed == nil || verified.Observed.Digest != digest {
		t.Fatalf("verified=%+v observed=%+v digest=%s", verified, verified.Observed, digest)
	}
}

// RECORDVISIBILITY MODE BRANCH: a pieces intent's 'visible' observation is
// held to the JOURNALED OBSERVED digest. The metainfo's digest
// (ContentDigest) — or any other digest — can never close one; unavailable
// and stale need no evidence; the manifest rule is untouched.
func TestPostgresRecordVisibilityPiecesModeHoldsObservationToJournal(t *testing.T) {
	store, _, verified, digest, remote := observedVerifiedFixture(t, "visibility-pieces")
	ctx := context.Background()

	observedAt := time.Now().UTC()
	base := VisibilityObservation{IntentID: verified.ID, NodeID: "node-a", Status: VisibilityVisible,
		Remote:         &RemoteObject{AccountID: remote.AccountID, ObjectID: remote.ObjectID, Version: remote.Version},
		Evidence:       &Verification{Method: EvidenceObservedFullReadV1, Algorithm: EvidenceAlgorithmSHA256, Digest: digest},
		ObservationSeq: 1, ObservedAt: observedAt}
	if err := store.RecordVisibility(ctx, base); err != nil {
		t.Fatalf("visible observation with the journaled digest: %v", err)
	}

	// The metainfo's digest is NOT acceptable evidence in this mode — the
	// manifest comparison would have accepted it, proving the branch.
	meta := base
	meta.NodeID = "node-b"
	meta.Evidence = &Verification{Method: EvidenceObservedFullReadV1, Algorithm: verified.DigestAlgorithm, Digest: verified.ContentDigest}
	if err := store.RecordVisibility(ctx, meta); !errors.Is(err, ErrInvalid) {
		t.Fatalf("visible observation with the METAINFO digest err=%v, want ErrInvalid", err)
	}

	// A fabricated digest fails closed too.
	fabricated := base
	fabricated.NodeID = "node-c"
	fabricated.ObservationSeq = 2
	fabricated.Evidence = &Verification{Method: EvidenceObservedFullReadV1, Algorithm: EvidenceAlgorithmSHA256, Digest: sha256Hex([]byte("outros bytes"))}
	if err := store.RecordVisibility(ctx, fabricated); !errors.Is(err, ErrInvalid) {
		t.Fatalf("visible observation with a fabricated digest err=%v, want ErrInvalid", err)
	}

	// unavailable/stale carry no evidence and are never held to a digest.
	unavailable := base
	unavailable.NodeID = "node-d"
	unavailable.Status = VisibilityUnavailable
	unavailable.Evidence = nil
	unavailable.Remote = nil
	if err := store.RecordVisibility(ctx, unavailable); err != nil {
		t.Fatalf("unavailable observation: %v", err)
	}

	// The accepted observation recorded the journaled digest.
	rows, err := store.Visibilities(ctx, verified.ID)
	if err != nil {
		t.Fatal(err)
	}
	var nodeA *VisibilityObservation
	for i := range rows {
		if rows[i].NodeID == "node-a" {
			nodeA = &rows[i]
		}
	}
	if nodeA == nil || nodeA.Status != VisibilityVisible || nodeA.Evidence == nil || nodeA.Evidence.Digest != digest {
		t.Fatalf("stored node-a observation=%+v, want visible with digest %s", nodeA, digest)
	}
}

// The manifest visibility rule is untouched: a manifest intent at
// remote_verified is still held to ContentDigest, and a pieces digest is
// refused there.
func TestPostgresRecordVisibilityManifestRuleUnchanged(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := stagedFixture()
	in.ID = "visibility-manifest"
	in.IdempotencyKey = "visibility-manifest-key"
	in.AssetID = "visibility-manifest-asset"
	created, err := store.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, created.ID, nodeLeaseForIntent(t, store.db, created.ID), "worker-visibility-manifest", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	started, err := store.StartPublishing(ctx, leaseFor(t, claimed))
	if err != nil {
		t.Fatal(err)
	}
	remote := RemoteObject{AccountID: created.TargetAccountID, ObjectID: "object-visibility-manifest", Version: "generation-visibility-manifest"}
	atRemote, err := store.RecordRemoteCreated(ctx, leaseFor(t, started), remote)
	if err != nil {
		t.Fatal(err)
	}
	proof := Verification{Method: EvidenceExactVersionFullRead, Algorithm: "sha256", Digest: created.ContentDigest}
	if _, err := store.RecordVerification(ctx, leaseFor(t, atRemote), proof); err != nil {
		t.Fatal(err)
	}
	observedAt := time.Now().UTC()
	ok := VisibilityObservation{IntentID: created.ID, NodeID: "node-manifest", Status: VisibilityVisible,
		Remote:   &RemoteObject{AccountID: remote.AccountID, ObjectID: remote.ObjectID, Version: remote.Version},
		Evidence: &proof, ObservationSeq: 1, ObservedAt: observedAt}
	if err := store.RecordVisibility(ctx, ok); err != nil {
		t.Fatalf("manifest visible observation: %v", err)
	}
	// A digest that is not the manifest's is refused there too.
	wrong := ok
	wrong.NodeID = "node-manifest-2"
	wrong.ObservationSeq = 2
	wrong.Evidence = &Verification{Method: EvidenceExactVersionFullRead, Algorithm: "sha256", Digest: sha256Hex([]byte("not the manifest digest"))}
	if err := store.RecordVisibility(ctx, wrong); !errors.Is(err, ErrInvalid) {
		t.Fatalf("manifest observation with a foreign digest err=%v, want ErrInvalid", err)
	}
}

// RED (A): the transition must not close on the journal alone. A caller that
// brings NO verdict is refused before any transaction (ErrInvalid), and a
// verdict diverging from the journaled evidence — other digest, other size,
// other revision, other identity — is refused before any write (ErrConflict).
// Nothing durable moves on any refusal; only a verdict that describes exactly
// what the journal attests closes the intent.
func TestPostgresRecordObservedVerificationRequiresMatchingReadbackVerdict(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	created, err := store.Create(ctx, torrentFixture("obs-verify-verdict"))
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, created.ID, nodeLeaseForIntent(t, store.db, created.ID), "worker-obs-verdict", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	started, err := store.StartPublishing(ctx, leaseFor(t, claimed))
	if err != nil {
		t.Fatal(err)
	}
	remote := RemoteObject{AccountID: created.TargetAccountID, ObjectID: "object-verdict", Version: "generation-verdict"}
	atRemote, err := store.RecordRemoteCreated(ctx, leaseFor(t, started), remote)
	if err != nil {
		t.Fatal(err)
	}
	seedObservedVerificationDriveRow(t, db, atRemote, remote.ObjectID, remote.Version)
	next, digest := journalObservedPass(t, journal, created, leaseFor(t, atRemote), remote, 1)
	before, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}

	honest := publicationverify.Result{AccountID: created.TargetAccountID, ObjectID: remote.ObjectID, Version: remote.Version,
		Size: created.Origin.Length, SHA256: digest}

	// No verdict at all (zero value): refused BEFORE any transaction.
	if _, err := store.RecordObservedVerification(ctx, next, publicationverify.Result{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("zero verdict err=%v, want ErrInvalid", err)
	}
	// Divergent digest: the caller read something else than the journal attests.
	wrongDigest := honest
	wrongDigest.SHA256 = sha256Hex([]byte("outros bytes lidos"))
	if _, err := store.RecordObservedVerification(ctx, next, wrongDigest); !errors.Is(err, ErrConflict) {
		t.Fatalf("divergent digest verdict err=%v, want ErrConflict", err)
	}
	// Divergent size.
	wrongSize := honest
	wrongSize.Size = honest.Size + 1
	if _, err := store.RecordObservedVerification(ctx, next, wrongSize); !errors.Is(err, ErrConflict) {
		t.Fatalf("divergent size verdict err=%v, want ErrConflict", err)
	}
	// Divergent revision: a verdict over ANOTHER revision never closes.
	wrongVersion := honest
	wrongVersion.Version = "generation-outra"
	if _, err := store.RecordObservedVerification(ctx, next, wrongVersion); !errors.Is(err, ErrConflict) {
		t.Fatalf("divergent revision verdict err=%v, want ErrConflict", err)
	}
	// Divergent identity: bytes of another object under this intent's name.
	wrongObject := honest
	wrongObject.ObjectID = "object-estrangeiro"
	if _, err := store.RecordObservedVerification(ctx, next, wrongObject); !errors.Is(err, ErrConflict) {
		t.Fatalf("divergent object verdict err=%v, want ErrConflict", err)
	}
	// Divergent account: bytes read under ANOTHER account never close this
	// intent's publication, even with every other field matching.
	wrongAccount := honest
	wrongAccount.AccountID = "outro@example.invalid"
	if _, err := store.RecordObservedVerification(ctx, next, wrongAccount); !errors.Is(err, ErrConflict) {
		t.Fatalf("divergent account verdict err=%v, want ErrConflict", err)
	}

	// Every refusal left the intent exactly where it was.
	after, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != RemoteCreated || after.Verification != nil || after.Observed != nil || after.Revision != before.Revision {
		t.Fatalf("refusals mutated the intent: state=%s verification=%+v observed=%+v rev=%d want rev=%d",
			after.State, after.Verification, after.Observed, after.Revision, before.Revision)
	}

	// Only the honest verdict — exactly what the journal attests — closes.
	verified, err := store.RecordObservedVerification(ctx, next, honest)
	if err != nil {
		t.Fatalf("honest verdict close: %v", err)
	}
	if verified.State != RemoteVerified || verified.Verification == nil || verified.Verification.Digest != digest {
		t.Fatalf("state=%s verification=%+v, want remote_verified with the journaled digest", verified.State, verified.Verification)
	}
}

// The head of the intent's operation key re-pointed at ANOTHER object (the
// identity row now binds a different drive_file_id): the journaled digest
// must never be validated against — nor close a publication about — another
// object, even with the revision unchanged. Restoring the object lets the
// same verdict close, proving the refusal was the object cross-check.
func TestPostgresRecordObservedVerificationHeadRepointedToAnotherObjectConflicts(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	created, err := store.Create(ctx, torrentFixture("obs-verify-repointed"))
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, created.ID, nodeLeaseForIntent(t, store.db, created.ID), "worker-obs-repointed", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	started, err := store.StartPublishing(ctx, leaseFor(t, claimed))
	if err != nil {
		t.Fatal(err)
	}
	remote := RemoteObject{AccountID: created.TargetAccountID, ObjectID: "object-repointed", Version: "generation-repointed"}
	atRemote, err := store.RecordRemoteCreated(ctx, leaseFor(t, started), remote)
	if err != nil {
		t.Fatal(err)
	}
	seedObservedVerificationDriveRow(t, db, atRemote, remote.ObjectID, remote.Version)
	next, digest := journalObservedPass(t, journal, created, leaseFor(t, atRemote), remote, 1)
	// The head identity row is re-pointed: ANOTHER object under the intent's
	// operation key, SAME revision. Verdict honest, journal intact — still a
	// conflict: the digest must never be tied to another object.
	if _, err := db.ExecContext(ctx, `UPDATE publication_drive_uploads SET drive_file_id='object-estrangeiro'
	 WHERE account_id=$1 AND destination_id=$2 AND idempotency_key=$3`,
		created.TargetAccountID, created.DestinationID, providerOperationKey(created)); err != nil {
		t.Fatal(err)
	}
	before, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	honest := publicationverify.Result{AccountID: created.TargetAccountID, ObjectID: remote.ObjectID, Version: remote.Version,
		Size: created.Origin.Length, SHA256: digest}
	if _, err := store.RecordObservedVerification(ctx, next, honest); !errors.Is(err, ErrConflict) {
		t.Fatalf("re-pointed head err=%v, want ErrConflict", err)
	}
	after, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != RemoteCreated || after.Verification != nil || after.Observed != nil || after.Revision != before.Revision {
		t.Fatalf("the refusal mutated the intent: state=%s revision=%d want %d", after.State, after.Revision, before.Revision)
	}
	// Restoring the object (same head revision) lets the SAME verdict close:
	// the refusal was precisely the object cross-check.
	if _, err := db.ExecContext(ctx, `UPDATE publication_drive_uploads SET drive_file_id=$4
	 WHERE account_id=$1 AND destination_id=$2 AND idempotency_key=$3`,
		created.TargetAccountID, created.DestinationID, providerOperationKey(created), remote.ObjectID); err != nil {
		t.Fatal(err)
	}
	verified, err := store.RecordObservedVerification(ctx, next, honest)
	if err != nil {
		t.Fatalf("close after restoring the object: %v", err)
	}
	if verified.State != RemoteVerified || verified.Verification == nil || verified.Verification.Digest != digest {
		t.Fatalf("state=%s verification=%+v, want remote_verified with the journaled digest", verified.State, verified.Verification)
	}
}

// TESTE (8) — RED (B): the HEAD moved (a later upload pinned a newer revision
// of the SAME object under the canonical operation key), but the JOURNALED
// revision is intact and pinned by the intent. The semantics under decision:
// "the JOURNALED revision closes, not the head" — the exact-version readback
// proves the journaled revision legible, and every consumer (visibility,
// playback) pins exact versions, so the close records remote_version = the
// journaled revision and stays honest.
func TestPostgresRecordObservedVerificationHeadMovedStillClosesFromJournaledRevision(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	created, err := store.Create(ctx, torrentFixture("obs-verify-headmoved"))
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, created.ID, nodeLeaseForIntent(t, store.db, created.ID), "worker-obs-headmoved", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	started, err := store.StartPublishing(ctx, leaseFor(t, claimed))
	if err != nil {
		t.Fatal(err)
	}
	remote := RemoteObject{AccountID: created.TargetAccountID, ObjectID: "object-headmoved", Version: "generation-headmoved"}
	atRemote, err := store.RecordRemoteCreated(ctx, leaseFor(t, started), remote)
	if err != nil {
		t.Fatal(err)
	}
	seedObservedVerificationDriveRow(t, db, atRemote, remote.ObjectID, remote.Version)
	next, digest := journalObservedPass(t, journal, created, leaseFor(t, atRemote), remote, 1)
	// The head advanced: a later upload pinned a NEWER revision of the SAME
	// object for the intent's operation key. The journaled revision is intact.
	if _, err := db.ExecContext(ctx, `UPDATE publication_drive_uploads SET revision_id='generation-headmoved-2'
	 WHERE account_id=$1 AND destination_id=$2 AND idempotency_key=$3`,
		created.TargetAccountID, created.DestinationID, providerOperationKey(created)); err != nil {
		t.Fatal(err)
	}
	readback := publicationverify.Result{AccountID: created.TargetAccountID, ObjectID: remote.ObjectID, Version: remote.Version,
		Size: created.Origin.Length, SHA256: digest}
	verified, err := store.RecordObservedVerification(ctx, next, readback)
	if err != nil {
		t.Fatalf("close with an advanced head err=%v, want the journaled revision to close", err)
	}
	if verified.State != RemoteVerified {
		t.Fatalf("state=%s, want remote_verified", verified.State)
	}
	// The close records the JOURNALED revision — not the head.
	if verified.Remote == nil || verified.Remote.Version != remote.Version || verified.Observed == nil || verified.Observed.DriveRevisionID != remote.Version {
		t.Fatalf("remote=%+v observed=%+v, want the journaled revision %q recorded, never the head", verified.Remote, verified.Observed, remote.Version)
	}
	var headRevision string
	if err := db.QueryRowContext(ctx, `SELECT revision_id FROM publication_drive_uploads
	 WHERE account_id=$1 AND destination_id=$2 AND idempotency_key=$3`,
		created.TargetAccountID, created.DestinationID, providerOperationKey(created)).Scan(&headRevision); err != nil {
		t.Fatal(err)
	}
	if headRevision != "generation-headmoved-2" {
		t.Fatalf("head revision=%q mutated by the close, want the advanced head untouched", headRevision)
	}
}
