package publicationintent

// Tests for READBACK EXPECTATION DERIVATION and the EPHEMERAL readback
// verdict (TestPostgresReadback*, TestVerifyReadback*): the expectation a
// publicationverify.Verify is held to is derived ONLY from the observed
// digest journal (0015) bound to the intent's journaled Drive revision
// (0013) — never from the provider's own answer. VerifyReadback executes
// the verification through the caller's read-only provider adapter and
// returns the ephemeral Result: these tests prove it performs NO state
// transition — the intent's state, revision and lease, the Drive upload
// journal and the observed-digest journal are identical before and after,
// on both a passing and a failing readback. They run against the disposable
// PostgreSQL database (dbtest).

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// readbackOrigin is the file origin the fixture pass journals (the shape
// provenFixtureRequest hands the pass constructor).
func readbackOrigin(size int64) OriginIdentity {
	return provenFixtureRequest(size).Origin
}

func TestPostgresReadbackExpectationDerivedFromJournaledDigest(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	in := journalFixtureIntent(t, store, "intent-readback-1")
	lease := journalClaim(t, store, db, in)
	size := int64(2048)
	pass := journalFixturePass(in.ID, size, 1, 0x10)
	if _, _, err := journal.Record(context.Background(), lease, pass, remoteFor(in)); err != nil {
		t.Fatal(err)
	}

	exp, err := journal.ReadbackExpectation(context.Background(), in.ID, readbackOrigin(size))
	if err != nil {
		t.Fatal(err)
	}
	if exp.AccountID != journalAccount || exp.ObjectID != journalObjectFor(in) || exp.Version != journalRevision {
		t.Fatalf("identity=%+v", exp)
	}
	if exp.Size != size || exp.SHA256 != pass.SHA256() {
		t.Fatalf("expectation=%+v want size=%d sha=%s", exp, size, pass.SHA256())
	}
}

func TestPostgresReadbackExpectationLatestAttemptWins(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	in := journalFixtureIntent(t, store, "intent-readback-2")
	lease := journalClaim(t, store, db, in)
	size := int64(512)
	var created bool
	if created, lease, err = journal.Record(context.Background(), lease, journalFixturePass(in.ID, size, 1, 0x20), remoteFor(in)); err != nil || !created {
		t.Fatal(err)
	}
	second := journalFixturePass(in.ID, size, 2, 0x30)
	if _, _, err = journal.Record(context.Background(), lease, second, remoteFor(in)); err != nil {
		t.Fatal(err)
	}

	exp, err := journal.ReadbackExpectation(context.Background(), in.ID, readbackOrigin(size))
	if err != nil {
		t.Fatal(err)
	}
	if exp.SHA256 != second.SHA256() {
		t.Fatalf("derived digest %s, want the highest attempt %s", exp.SHA256, second.SHA256())
	}
}

func TestPostgresReadbackExpectationMissingJournalIsNotFound(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	in := journalFixtureIntent(t, store, "intent-readback-3")
	journalClaim(t, store, db, in)

	if _, err := journal.ReadbackExpectation(context.Background(), in.ID, readbackOrigin(64)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err=%v want ErrNotFound", err)
	}
}

func TestPostgresReadbackExpectationInvalidArgsFailBeforeAnyQuery(t *testing.T) {
	// A closed pool proves the refusal happens BEFORE any database activity:
	// an invalid submission fails with ErrInvalid, not with the pool error.
	closed := dbtest.NewIsolatedDB(t) // any pool; closed below
	journal, err := NewObservedDigestStore(closed)
	if err != nil {
		t.Fatal(err)
	}
	_ = closed.Close()
	if _, err := journal.ReadbackExpectation(nil, "", OriginIdentity{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil ctx: err=%v want ErrInvalid", err)
	}
	if _, err := journal.ReadbackExpectation(context.Background(), " ", fixtureOrigin(1)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("blank intent: err=%v want ErrInvalid", err)
	}
	if _, err := journal.ReadbackExpectation(context.Background(), "intent-x", OriginIdentity{InfoHash: "zz", FileIndex: -1, Offset: 0, Length: 1}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad origin: err=%v want ErrInvalid", err)
	}
}

func TestPostgresReadbackExpectationHeadAdvancedDerivesJournaledRevision(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	in := journalFixtureIntent(t, store, "intent-readback-4")
	lease := journalClaim(t, store, db, in)
	size := int64(256)
	// The journaled pass is built over KNOWN content, so the fake provider
	// can later serve exactly the bytes the journaled digest attests.
	content := bytes.Repeat([]byte{'r'}, int(size))
	if _, lease, err = journal.Record(context.Background(), lease, journalPassForContent(in.ID, content, 1), remoteFor(in)); err != nil {
		t.Fatal(err)
	}
	// A newer upload moved the Drive journal's pinned revision of the SAME
	// object: the journaled revision is intact, and FATIA 3/3 FIXES the
	// semantics "the JOURNALED revision closes, not the head" — the
	// expectation is still derived from the journaled revision, and the
	// exact-version readback proves it legible. Only a re-pointed object or a
	// vanished identity row is a conflict (see
	// TestPostgresReadbackExpectationMissingUploadRowConflicts).
	if _, err := db.Exec(`UPDATE publication_drive_uploads SET revision_id='rev-superseding' WHERE idempotency_key=$1`, providerOperationKey(in)); err != nil {
		t.Fatal(err)
	}
	exp, err := journal.ReadbackExpectation(context.Background(), in.ID, readbackOrigin(size))
	if err != nil {
		t.Fatalf("advanced head err=%v, want the expectation derived from the journaled revision", err)
	}
	if exp.Version != journalRevision {
		t.Fatalf("expectation version=%q, want the JOURNALED revision %q, never the head", exp.Version, journalRevision)
	}
	// The journaled revision is legible: a full read of the exact revision
	// against a provider that still serves it passes.
	sum := sha256.Sum256(content)
	req := hex.EncodeToString(sum[:])
	exp, err = journal.ReadbackExpectation(context.Background(), in.ID, readbackOrigin(size))
	if err != nil {
		t.Fatal(err)
	}
	provider := &readbackFakeProvider{account: journalAccount, object: journalObjectFor(in), version: journalRevision, content: content}
	result, err := VerifyReadback(context.Background(), journal, in.ID, readbackOrigin(size),
		func(publicationverify.Expectation) (publicationverify.Provider, error) { return provider, nil })
	if err != nil {
		t.Fatalf("readback of the journaled revision under an advanced head err=%v, want a pass", err)
	}
	if result.Version != journalRevision || result.SHA256 != req {
		t.Fatalf("readback=%+v, want the journaled revision %q with digest %s", result, journalRevision, req)
	}
}

func TestPostgresReadbackExpectationMissingUploadRowConflicts(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	in := journalFixtureIntent(t, store, "intent-readback-5")
	lease := journalClaim(t, store, db, in)
	size := int64(128)
	if _, _, err := journal.Record(context.Background(), lease, journalFixturePass(in.ID, size, 1, 0x50), remoteFor(in)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM publication_drive_uploads WHERE idempotency_key=$1`, providerOperationKey(in)); err != nil {
		t.Fatal(err)
	}
	if _, err := journal.ReadbackExpectation(context.Background(), in.ID, readbackOrigin(size)); !errors.Is(err, ErrConflict) {
		t.Fatalf("err=%v want ErrConflict", err)
	}
}

// readbackFakeProvider is the caller-side read-only verification provider
// (in production the publicationdrive.ReadOnlyVerify adapter): it serves
// exactly the bytes its content names, plus counters the ephemeral-verdict
// test uses to prove the documented call shape.
type readbackFakeProvider struct {
	account, object, version string
	content                  []byte
	metaCalls, openCalls     int
}

func (p *readbackFakeProvider) Lookup(ctx context.Context, accountID, objectID string) (publicationverify.Metadata, error) {
	p.metaCalls++
	if accountID != p.account || objectID != p.object {
		return publicationverify.Metadata{}, errors.New("foreign object")
	}
	if err := ctx.Err(); err != nil {
		return publicationverify.Metadata{}, err
	}
	return publicationverify.Metadata{AccountID: p.account, ObjectID: p.object, Version: p.version, Size: int64(len(p.content))}, nil
}

func (p *readbackFakeProvider) OpenVersion(ctx context.Context, accountID, objectID, version string) (io.ReadCloser, error) {
	p.openCalls++
	if accountID != p.account || objectID != p.object || version != p.version {
		return nil, errors.New("foreign version")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(p.content)), nil
}

// readbackStateSnapshot captures every durable row the readback must not
// move: the intent's state/revision/lease, the Drive upload journal and the
// observed-digest journal.
type readbackStateSnapshot struct {
	intentState        string
	revision           int64
	leaseOwner         string
	fencingToken       int64
	remoteObject       string
	remoteVersion      string
	verificationMethod string
	verificationDigest string
	verifiedAt         string
	uploadRev          string
	journalRows        int
}

// mustSnapshot reads the intent's durable state and the Drive upload
// journal row (keyed by the CANONICAL provider operation key).
func mustSnapshot(t *testing.T, db *sql.DB, intentID string, in Intent) readbackStateSnapshot {
	t.Helper()
	var s readbackStateSnapshot
	if err := db.QueryRow(`SELECT state, revision, coalesce(lease_owner,''), fencing_token,
	 coalesce(remote_object_id,''), coalesce(remote_version,''),
	 coalesce(verification_method,''), coalesce(verification_digest,''), coalesce(verified_at::text,'')
	 FROM publication_intents WHERE id=$1`,
		intentID).Scan(&s.intentState, &s.revision, &s.leaseOwner, &s.fencingToken,
		&s.remoteObject, &s.remoteVersion, &s.verificationMethod, &s.verificationDigest, &s.verifiedAt); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT revision_id FROM publication_drive_uploads WHERE idempotency_key=$1`,
		providerOperationKey(in)).Scan(&s.uploadRev); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM publication_observed_digests WHERE intent_id=$1`, intentID).Scan(&s.journalRows); err != nil {
		t.Fatal(err)
	}
	return s
}

// journalPassForContent builds a complete fixture pass whose observed
// digest IS the SHA-256 of content, so the fake provider serves exactly the
// bytes the journaled digest attests (a digest cannot be inverted, so the
// fixture is derived from the content rather than the other way round).
func journalPassForContent(intentID string, content []byte, attempt int) ObservedPass {
	sum := sha256.Sum256(content)
	req := provenFixtureRequest(int64(len(content)))
	req.OwnerID = fixtureOwner
	req.IntentID = intentID
	return newPass(req, int64(len(content)), hex.EncodeToString(sum[:]), attempt)
}

func TestVerifyReadbackEphemeralVerdictWithoutStateTransition(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	in := journalFixtureIntent(t, store, "intent-readback-6")
	lease := journalClaim(t, store, db, in)
	size := int64(4096)
	content := bytes.Repeat([]byte{0xA5}, int(size))
	pass := journalPassForContent(in.ID, content, 1)
	if _, _, err := journal.Record(context.Background(), lease, pass, remoteFor(in)); err != nil {
		t.Fatal(err)
	}
	provider := &readbackFakeProvider{account: journalAccount, object: journalObjectFor(in), version: journalRevision, content: content}

	before := mustSnapshot(t, db, in.ID, in)
	var boundTo publicationverify.Expectation
	result, err := VerifyReadback(context.Background(), journal, in.ID, readbackOrigin(size),
		func(exp publicationverify.Expectation) (publicationverify.Provider, error) {
			boundTo = exp // the binder sees the SINGLE derived expectation
			return provider, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if boundTo.SHA256 != pass.SHA256() || boundTo.ObjectID != journalObjectFor(in) || boundTo.Version != journalRevision {
		t.Fatalf("binder saw %+v, want the derived expectation", boundTo)
	}
	after := mustSnapshot(t, db, in.ID, in)

	if result.AccountID != journalAccount || result.ObjectID != journalObjectFor(in) ||
		result.Version != journalRevision || result.Size != size || result.SHA256 != pass.SHA256() {
		t.Fatalf("verdict=%+v", result)
	}
	if provider.metaCalls != 2 || provider.openCalls != 1 { // before + after metadata, one body
		t.Fatalf("provider calls meta=%d open=%d", provider.metaCalls, provider.openCalls)
	}
	if before != after {
		t.Fatalf("state moved: before=%+v after=%+v", before, after)
	}
}

func TestVerifyReadbackMismatchLeavesStateUntouched(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	in := journalFixtureIntent(t, store, "intent-readback-7")
	lease := journalClaim(t, store, db, in)
	size := int64(1024)
	pass := journalFixturePass(in.ID, size, 1, 0x70)
	if _, _, err := journal.Record(context.Background(), lease, pass, remoteFor(in)); err != nil {
		t.Fatal(err)
	}
	provider := &readbackFakeProvider{account: journalAccount, object: journalObjectFor(in), version: journalRevision,
		content: bytes.Repeat([]byte{0xEE}, int(size))}
	before := mustSnapshot(t, db, in.ID, in)

	_, err = VerifyReadback(context.Background(), journal, in.ID, readbackOrigin(size),
		func(_ publicationverify.Expectation) (publicationverify.Provider, error) { return provider, nil })
	if !errors.Is(err, publicationverify.ErrDigestMismatch) {
		t.Fatalf("err=%v want ErrDigestMismatch", err)
	}
	after := mustSnapshot(t, db, in.ID, in)
	if before != after {
		t.Fatalf("state moved on failure: before=%+v after=%+v", before, after)
	}
}

func TestVerifyReadbackInvalidArgsFailClosed(t *testing.T) {
	bind := func(_ publicationverify.Expectation) (publicationverify.Provider, error) {
		return &readbackFakeProvider{}, nil
	}
	if _, err := VerifyReadback(context.Background(), nil, "i", fixtureOrigin(1), bind); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil store: err=%v want ErrInvalid", err)
	}
	journal := &ObservedDigestStore{}
	if _, err := VerifyReadback(nil, journal, "i", fixtureOrigin(1), bind); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil ctx: err=%v want ErrInvalid", err)
	}
	if _, err := VerifyReadback(context.Background(), journal, "i", fixtureOrigin(1), nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil bind: err=%v want ErrInvalid", err)
	}
	if _, err := VerifyReadback(context.Background(), journal, "i", fixtureOrigin(1),
		func(_ publicationverify.Expectation) (publicationverify.Provider, error) { return nil, nil }); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bind yielding nil provider: err=%v want ErrInvalid", err)
	}
}

// TestPostgresReadbackExpectationSurvivesLeaseReacquisition (briefing test 8):
// the pass was journaled under an OLD fencing token; the lease is then
// released and RE-ACQUIRED by another worker (fresh fencing token). Latest
// and ForIntent filter by NOTHING lease-related, so the expectation must
// still derive, unchanged — a digest does not expire with the lease that
// recorded it.
func TestPostgresReadbackExpectationSurvivesLeaseReacquisition(t *testing.T) {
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
	in := journalFixtureIntent(t, store, "intent-readback-8")
	lease := journalClaim(t, store, db, in)
	size := int64(2048)
	pass := journalFixturePass(in.ID, size, 1, 0x80)
	// Record advances the revision and returns the REFRESHED lease; Release
	// CAS-checks that exact copy, so the stale one cannot release.
	var refreshed Lease
	if _, refreshed, err = journal.Record(ctx, lease, pass, remoteFor(in)); err != nil {
		t.Fatal(err)
	}
	lease = refreshed
	expOld, err := journal.ReadbackExpectation(ctx, in.ID, readbackOrigin(size))
	if err != nil {
		t.Fatal(err)
	}

	if err := store.Release(ctx, lease); err != nil {
		t.Fatal(err)
	}
	reacquired, err := store.Claim(ctx, in.ID, nodeLeaseForIntent(t, store.db, in.ID), "worker-readback-next", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if reacquired.Lease == nil || reacquired.Lease.WorkerID == lease.WorkerID || reacquired.Lease.FencingToken == lease.FencingToken {
		t.Fatalf("re-acquired lease %+v is not a distinct lease of %+v", reacquired.Lease, lease)
	}

	expNew, err := journal.ReadbackExpectation(ctx, in.ID, readbackOrigin(size))
	if err != nil {
		t.Fatalf("derivation must not depend on the recording lease: %v", err)
	}
	if expNew != expOld {
		t.Fatalf("expectation moved after lease re-acquisition: %+v != %+v", expNew, expOld)
	}
}

// TestVerifyReadbackTwoDistinctLeasesEphemeralForSameIntent (briefing test 9):
// worker A journals and verifies under fencing A, then worker B re-claims
// with a DIFFERENT fencing token and also computes a verdict for the SAME
// intent. Both verdicts must match the journaled digest, and the snapshot
// (state, revision, lease, remote identity, verification_*) must be
// identical before and after EACH verification: two workers verifying never
// move the intent.
func TestVerifyReadbackTwoDistinctLeasesEphemeralForSameIntent(t *testing.T) {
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
	in := journalFixtureIntent(t, store, "intent-readback-9")
	size := int64(1536)
	content := bytes.Repeat([]byte{0xC3}, int(size))
	pass := journalPassForContent(in.ID, content, 1)

	leaseA := journalClaim(t, store, db, in)
	if _, refreshed, err := journal.Record(ctx, leaseA, pass, remoteFor(in)); err != nil {
		t.Fatal(err)
	} else {
		leaseA = refreshed
	}
	providerA := &readbackFakeProvider{account: journalAccount, object: journalObjectFor(in), version: journalRevision, content: content}
	afterA, err := VerifyReadback(ctx, journal, in.ID, readbackOrigin(size),
		func(_ publicationverify.Expectation) (publicationverify.Provider, error) { return providerA, nil })
	if err != nil {
		t.Fatal(err)
	}

	if err := store.Release(ctx, leaseA); err != nil {
		t.Fatal(err)
	}
	claimedB, err := store.Claim(ctx, in.ID, nodeLeaseForIntent(t, store.db, in.ID), "worker-readback-b", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if claimedB.Lease == nil || claimedB.Lease.WorkerID == leaseA.WorkerID || claimedB.Lease.FencingToken == leaseA.FencingToken {
		t.Fatalf("worker B lease %+v is not distinct from A's %+v", claimedB.Lease, leaseA)
	}
	providerB := &readbackFakeProvider{account: journalAccount, object: journalObjectFor(in), version: journalRevision, content: content}
	beforeB := mustSnapshot(t, db, in.ID, in)
	afterB, err := VerifyReadback(ctx, journal, in.ID, readbackOrigin(size),
		func(_ publicationverify.Expectation) (publicationverify.Provider, error) { return providerB, nil })
	if err != nil {
		t.Fatal(err)
	}
	afterBSnap := mustSnapshot(t, db, in.ID, in)

	if afterA.SHA256 != pass.SHA256() || afterB.SHA256 != pass.SHA256() || afterA != afterB {
		t.Fatalf("verdicts diverge: A=%+v B=%+v digest=%s", afterA, afterB, pass.SHA256())
	}
	if beforeB != afterBSnap {
		t.Fatalf("worker B's verdict moved the intent: before=%+v after=%+v", beforeB, afterBSnap)
	}
}

// TestPostgresReadbackExpectationRejectsDivergentRemoteObject (briefing
// test 10): the drive_file_id resolved from the upload journal (0013) must
// be cross-checked against the remote identity the intent itself pins
// (Intent.Remote.ObjectID); a divergence — the intent re-pointed after the
// pass was journaled — is a conflict, never silently verified.
func TestPostgresReadbackExpectationRejectsDivergentRemoteObject(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	in := journalFixtureIntent(t, store, "intent-readback-10")
	lease := journalClaim(t, store, db, in)
	size := int64(96)
	if _, _, err := journal.Record(context.Background(), lease, journalFixturePass(in.ID, size, 1, 0x90), remoteFor(in)); err != nil {
		t.Fatal(err)
	}
	// The intent's pinned remote object diverges from the upload journal row.
	if _, err := db.Exec(`UPDATE publication_intents SET remote_object_id='obj-divergent' WHERE id=$1`, in.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := journal.ReadbackExpectation(context.Background(), in.ID, readbackOrigin(size)); !errors.Is(err, ErrConflict) {
		t.Fatalf("err=%v want ErrConflict", err)
	}
}
