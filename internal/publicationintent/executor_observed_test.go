package publicationintent

// FATIA 2/3 + 3/3 — the OBSERVED-DIGEST JOURNAL inside the Executor's lease
// cycle for torrent_v1_pieces intents. On Execute, a pieces intent runs the
// observed cycle under ONE lease: UploadObserved (proven bodies, guard on
// every read, canonical provider key providerOperationKey) → RecordRemoteCreated
// (identity) → ObservedDigestStore.Record (the journaled digest), each commit
// rebinding the leaseKeeper's lease to the revision it advanced. FATIA 3/3
// CLOSES the cycle: the readback expectation is derived ONLY from the
// journaled record (ReadbackExpectation), the exact pinned revision is read
// back in full (publicationverify.Verify), and the pass is recorded durably
// by RecordObservedVerification (migration 0017, whose evidence is re-derived
// from the journal inside its own lease CAS) — the intent ENDS at
// remote_verified, with the recorded verification carrying the observed
// mode's own method observed_sha256_full_read_v1 and the JOURNALED digest
// (never the metainfo's digest in ContentDigest).
//
// The provider is a fake whose successful Upload writes the Drive upload
// journal row (0013) exactly like the real adapter's SQL state store, so
// Record's revision-pinning check runs for real against disposable
// PostgreSQL. The source is the proven-body fixture: whole pieces, one
// sequential pass, the digest computed by the body itself.

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// piecesMetaDigest is the fixed stand-in for the approved metainfo's digest:
// a valid sha256-hex admission artifact that is NOT the content's digest, so
// a test that journaled the manifest digest instead of the OBSERVED digest
// would fail loudly.
var piecesMetaDigest = sha256Hex([]byte("metainfo-aprovado - este hex NAO e o digest do conteudo"))

// piecesAuthorizer allows every bind: the executor-level pieces tests care
// about lease/journal sequencing, not about the bind fields (covered by the
// manifest-path authorizer tests).
type piecesAuthorizer struct {
	mu     sync.Mutex
	denied bool
}

func (a *piecesAuthorizer) Authorize(context.Context, Authorization) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.denied {
		return errors.New("pieces fixture: authorization revoked")
	}
	return nil
}

func (a *piecesAuthorizer) setDenied(v bool) { a.mu.Lock(); a.denied = v; a.mu.Unlock() }

// piecesDriveFake wraps the package's fixture publisher and, on a successful
// Upload, writes the publication_drive_uploads row (0013) the Drive adapter's
// SQL state store writes in production — binding the intent's identity to the
// revision Drive reported for the bytes. Without that row, the journal's
// Record must refuse the digest (ErrConflict), which the fake also lets a
// test prove by skipping the write.
type piecesDriveFake struct {
	UploadProvider
	db *sql.DB

	mu           sync.Mutex
	journalCalls int
	skipJournal  bool
}

func (p *piecesDriveFake) Upload(ctx context.Context, account, destination, key string, size int64, body io.Reader) (RemoteObject, error) {
	remote, err := p.UploadProvider.Upload(ctx, account, destination, key, size, body)
	p.mu.Lock()
	defer p.mu.Unlock()
	if remote.ObjectID == "" || remote.Version == "" {
		return remote, err
	}
	if p.skipJournal {
		return remote, err
	}
	// The real adapter's SQL state store journals the revision RIGHT AFTER
	// the transfer, before any response reaches the executor — including a
	// response that is then lost. Mirror that: the row exists whenever the
	// provider created the object, whatever happened to the acknowledgement.
	if _, dbErr := p.db.ExecContext(ctx, `INSERT INTO publication_drive_uploads
	 (account_id, destination_id, idempotency_key, drive_file_id, drive_folder_id, revision_id)
	 VALUES ($1,$2,$3,$4,'folder-fixture',$5)
	 ON CONFLICT (account_id, destination_id, idempotency_key) DO UPDATE SET revision_id=EXCLUDED.revision_id`,
		account, destination, key, remote.ObjectID, remote.Version); dbErr != nil {
		return remote, dbErr
	}
	p.journalCalls++
	return remote, err
}

func (p *piecesDriveFake) journaledUploads() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.journalCalls
}

// counts proxies the fixture publisher's counters (embedding an interface
// does not promote them).
func (p *piecesDriveFake) counts() (uploads, keyLookups, reads int) {
	return p.UploadProvider.(*fixturePublisher).counts()
}

// restarts proxies the fixture publisher's restart counter.
func (p *piecesDriveFake) restarts() int {
	fixture := p.UploadProvider.(*fixturePublisher)
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	return fixture.restarts
}

// seedPiecesDriveRow inserts the Drive upload journal row (0013) a previous
// worker's adapter left behind: the identity bound to revision.
func seedPiecesDriveRow(t *testing.T, db *sql.DB, in Intent, object, revision string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), `INSERT INTO publication_drive_uploads
	 (account_id, destination_id, idempotency_key, drive_file_id, drive_folder_id, revision_id)
	 VALUES ($1,$2,$3,$4,'folder-fixture',$5)
	 ON CONFLICT (account_id, destination_id, idempotency_key) DO UPDATE SET revision_id=EXCLUDED.revision_id`,
		in.TargetAccountID, in.DestinationID, providerOperationKey(in), object, revision); err != nil {
		t.Fatal(err)
	}
}

// piecesFixture builds one executor over disposable PostgreSQL wired for the
// observed cycle: fake provider with the Drive journal write, proven-body
// stager over content, the observed-digest journal store, and a pieces intent
// whose origin is exactly the body's. The executor's Stager remains a plain
// snapshot stager — the pieces cycle must never open it.
func piecesFixture(t *testing.T, content []byte, id string) (*Store, *Executor, *piecesDriveFake, *provenFixtureStager, *piecesAuthorizer, Intent) {
	t.Helper()
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	origin := fixtureOrigin(int64(len(content)))
	in := torrentFixture(id)
	in.ContentSize = int64(len(content))
	// The METAINFO digest is an ADMISSION artifact and is deliberately NOT
	// the content's digest: every test is self-proving (the journaled observed
	// digest equals sha256(content) and differs from ContentDigest).
	in.ContentDigest = piecesMetaDigest
	in.Origin = &origin
	created, err := store.Create(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	provider := &piecesDriveFake{UploadProvider: newFixturePublisher(), db: db}
	stager := &provenFixtureStager{open: bytesBody(content)}
	authz := &piecesAuthorizer{}
	executor := &Executor{Store: store, Node: nodeLeaseForIntent(t, store.db, created.ID), Provider: provider, Stager: &fixtureStager{path: "/disposable/never-opened.bin"},
		ObservedStager: stager, ObservedDigests: journal, Authorizer: authz, LeaseTTL: time.Minute}
	return store, executor, provider, stager, authz, created
}

// piecesJournalsFor returns the intent's journaled passes, failing the test
// on store errors.
func piecesJournalsFor(t *testing.T, journal *ObservedDigestStore, intentID string) []JournaledDigest {
	t.Helper()
	rows, err := journal.ForIntent(context.Background(), intentID)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// The happy path: one Execute drives a staged pieces intent through upload →
// remote identity → journaled observed digest → readback of the exact pinned
// revision → the durable observed verification, under the same lease, and
// ENDS at remote_verified: the verification carries the observed mode's OWN
// method (observed_sha256_full_read_v1) and the JOURNALED digest, which is
// NOT the metainfo's digest in ContentDigest. The lease is released and every
// commit advanced the revision through its rebinding.
func TestExecutePiecesModeUploadsJournalsAndEndsAtRemoteVerified(t *testing.T) {
	content := []byte("disposable pieces-mode upload journaled under the lease")
	store, executor, provider, stager, _, created := piecesFixture(t, content, "executor-pieces-happy")
	ctx := context.Background()

	// Every leased commit advanced the revision: the keeper's initial
	// renewal, StartPublishing, RecordRemoteCreated and the journal's Record
	// — the lease rebound between them, or the last commit would have failed
	// ErrLeaseLost.
	before, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	in, err := executor.Execute(ctx, created.OwnerID, created.ID, "worker-pieces-happy")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if in.State != RemoteVerified {
		t.Fatalf("state=%s, want remote_verified (fatia 3/3 closes the cycle from the journaled evidence)", in.State)
	}
	sum := sha256Hex(content)
	if in.Verification == nil || in.Verification.Method != EvidenceObservedFullReadV1 ||
		in.Verification.Algorithm != EvidenceAlgorithmSHA256 || in.Verification.Digest != sum {
		t.Fatalf("verification=%+v, want observed_sha256_full_read_v1/sha256/%s (the journaled digest, never ContentDigest)", in.Verification, sum)
	}
	if in.Observed == nil || in.Observed.Digest != sum || in.Observed.DriveRevisionID != in.Remote.Version {
		t.Fatalf("observed=%+v, want the journaled digest bound to the pinned revision", in.Observed)
	}
	if in.Verification.Digest == in.ContentDigest {
		t.Fatal("verification recorded the METAINFO digest; the journal was bypassed")
	}
	if in.Remote == nil || in.Remote.ObjectID == "" || in.Remote.Version == "" {
		t.Fatalf("remote=%+v, want the provider's identity with a pinned revision", in.Remote)
	}
	if uploads, keyLookups, reads := provider.counts(); uploads != 1 || keyLookups != 1 || reads != 2 {
		t.Fatalf("provider usage uploads=%d idem_lookups=%d reads=%d, want one upload, one lookup and the readback's two exact-version lookups", uploads, keyLookups, reads)
	}
	if opened := len(stager.bodies); opened != 1 {
		t.Fatalf("proven stager opened %d times, want exactly one body per attempt", opened)
	}

	rows := piecesJournalsFor(t, executor.ObservedDigests, created.ID)
	if len(rows) != 1 {
		t.Fatalf("journal rows=%d, want the one complete pass", len(rows))
	}
	row := rows[0]
	if row.Pass.Attempt() != 1 || row.Pass.SHA256() != sum || row.Pass.Origin() != *created.Origin || row.Pass.Size() != in.ContentSize {
		t.Fatalf("journaled pass attempt=%d digest=%s origin=%+v size=%d, want attempt 1, %s, the intent's origin", row.Pass.Attempt(), row.Pass.SHA256(), row.Pass.Origin(), row.Pass.Size(), sum)
	}
	if row.DriveRevisionID != in.Remote.Version || row.IdempotencyKey != in.IdempotencyKey || row.DestinationID != in.DestinationID {
		t.Fatalf("journal identity=(rev %q key %q dest %q), want the upload's revision and the intent's identity", row.DriveRevisionID, row.IdempotencyKey, row.DestinationID)
	}
	if provider.journaledUploads() != 1 {
		t.Fatalf("drive journal writes=%d, want one (the fake adapter's SQL state store)", provider.journaledUploads())
	}

	// Every leased commit advanced the revision: StartPublishing,
	// RecordRemoteCreated, the journal's Record and RecordObservedVerification
	// — the lease rebound between them, or the last commit would have failed
	// ErrLeaseLost.
	after, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Revision != before.Revision+7 {
		// From the pre-Execute revision: Claim, the keeper's renewal,
		// StartPublishing, RecordRemoteCreated, the journal's Record, the
		// observed verification and the final Release each advance the revision
		// exactly once — the lease rebound between all of them.
		t.Fatalf("revision=%d, want %d (claim+renew+4 commits+release, lease rebound between them)", after.Revision, before.Revision+7)
	}
	if after.Lease != nil {
		t.Fatalf("lease=%+v left held after Execute", after.Lease)
	}

	// Terminal resume: the intent is remote_verified — Execute returns it
	// untouched, before the claim: no upload, no readback, no journal write.
	in2, err := executor.Execute(ctx, created.OwnerID, created.ID, "worker-pieces-resume")
	if err != nil {
		t.Fatalf("second Execute: %v", err)
	}
	if in2.State != RemoteVerified || in2.Verification == nil || in2.Verification.Digest != sum {
		t.Fatalf("resume state=%s verification=%+v", in2.State, in2.Verification)
	}
	if uploads, _, reads := provider.counts(); uploads != 1 || reads != 2 {
		t.Fatalf("resume provider usage uploads=%d reads=%d, want no second upload and no second readback", uploads, reads)
	}
	if rows := piecesJournalsFor(t, executor.ObservedDigests, created.ID); len(rows) != 1 {
		t.Fatalf("resume journal rows=%d, want the original evidence untouched", len(rows))
	}
}

// A lost upload response is NOT evidence: the attempt ended uncleanly for the
// caller, nothing is journaled, and the intent stays resumable in publishing.
// The next Execute recovers the create through the canonical idempotency key,
// records the identity and — with no pass from this call — journals a fresh
// OBSERVATION pass (attempt 0), without uploading again; fatia 3/3 then
// closes the cycle from that journaled evidence (remote_verified).
func TestExecutePiecesModeLostResponseRecoversThroughOperationKeyAndJournalsObservationPass(t *testing.T) {
	content := []byte("disposable pieces-mode lost-response recovery")
	store, executor, provider, _, _, created := piecesFixture(t, content, "executor-pieces-lost")
	provider.UploadProvider.(*fixturePublisher).loseNextResponse = true
	ctx := context.Background()

	if _, err := executor.Execute(ctx, created.OwnerID, created.ID, "worker-pieces-lost"); err == nil {
		t.Fatal("Execute with a lost upload response must fail")
	}
	after, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != Publishing {
		t.Fatalf("state=%s after a lost response, want resumable publishing", after.State)
	}
	if rows := piecesJournalsFor(t, executor.ObservedDigests, created.ID); len(rows) != 0 {
		t.Fatalf("journal rows=%d after a lost response, want none", len(rows))
	}

	in, err := executor.Execute(ctx, created.OwnerID, created.ID, "worker-pieces-recover")
	if err != nil {
		t.Fatalf("recovery Execute: %v", err)
	}
	if in.State != RemoteVerified || in.Verification == nil || in.Verification.Method != EvidenceObservedFullReadV1 || in.Verification.Digest != sha256Hex(content) {
		t.Fatalf("recovery state=%s verification=%+v", in.State, in.Verification)
	}
	if uploads, _, reads := provider.counts(); uploads != 1 || reads != 2 {
		t.Fatalf("provider usage uploads=%d reads=%d, want the recovery to reuse the created object and run the readback", uploads, reads)
	}
	rows := piecesJournalsFor(t, executor.ObservedDigests, created.ID)
	if len(rows) != 1 || rows[0].Pass.Attempt() != 0 {
		t.Fatalf("journaled rows=%+v, want one OBSERVATION pass with attempt 0", rows)
	}
	if rows[0].Pass.SHA256() != sha256Hex(content) || rows[0].DriveRevisionID != in.Remote.Version {
		t.Fatalf("observation digest=%s revision=%q, want the body's digest bound to the recovered revision", rows[0].Pass.SHA256(), rows[0].DriveRevisionID)
	}
}

// A crash between the identity commit and the journal commit (the intent is
// already remote_created, nothing journaled yet) is recovered by an
// observation pass: Execute must not upload again, must journal attempt 0,
// and — fatia 3/3 — must then close the cycle: the observation pass's
// journaled digest is the readback expectation, and the durable observed
// verification ends the intent at remote_verified.
func TestExecutePiecesModeResumeBetweenIdentityAndJournalObservesInsteadOfUploading(t *testing.T) {
	content := []byte("disposable pieces-mode crash between identity and journal")
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	origin := fixtureOrigin(int64(len(content)))
	in := torrentFixture("executor-pieces-crash")
	in.ContentSize = int64(len(content))
	in.Origin = &origin
	created, err := store.Create(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	// The previous worker: claimed, publishing, identity recorded, lease
	// released when it died — no journal row.
	claimed, err := store.Claim(context.Background(), created.ID, nodeLeaseForIntent(t, store.db, created.ID), "worker-crashed", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	started, err := store.StartPublishing(context.Background(), leaseFor(t, claimed))
	if err != nil {
		t.Fatal(err)
	}
	seedPiecesDriveRow(t, db, in, journalObjectFor(in), journalRevision)
	withRemote, err := store.RecordRemoteCreated(context.Background(), leaseFor(t, started), remoteFor(in))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Release(context.Background(), leaseFor(t, withRemote)); err != nil {
		t.Fatal(err)
	}

	provider := &piecesDriveFake{UploadProvider: newFixturePublisher(), db: db}
	// The previous worker DID create the object at the provider (its upload
	// journal row pins the revision); only the acknowledgement was lost. The
	// readback (fatia 3/3) reads that exact revision back, so the fake must
	// serve it — the same registration the lookup fixtures do.
	p := provider.UploadProvider.(*fixturePublisher)
	p.mu.Lock()
	p.byObject[journalAccount+"\x00"+journalObjectFor(in)] = fixtureRemote{
		metadata: publicationverify.Metadata{AccountID: journalAccount, ObjectID: journalObjectFor(in), Version: journalRevision, Size: int64(len(content))},
		data:     append([]byte(nil), content...)}
	p.mu.Unlock()
	stager := &provenFixtureStager{open: bytesBody(content)}
	executor := &Executor{Store: store, Node: nodeLeaseForIntent(t, store.db, created.ID), Provider: provider, Stager: &fixtureStager{path: "/disposable/never-opened.bin"},
		ObservedStager: stager, ObservedDigests: journal, Authorizer: &piecesAuthorizer{}, LeaseTTL: time.Minute}

	got, err := executor.Execute(context.Background(), created.OwnerID, created.ID, "worker-recovery")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got.State != RemoteVerified || got.Verification == nil || got.Verification.Method != EvidenceObservedFullReadV1 || got.Verification.Digest != sha256Hex(content) {
		t.Fatalf("state=%s verification=%+v", got.State, got.Verification)
	}
	if uploads, _, reads := provider.counts(); uploads != 0 || reads != 2 {
		t.Fatalf("provider usage uploads=%d reads=%d, want no upload on the recovery path and the readback's two lookups", uploads, reads)
	}
	if opened := len(stager.bodies); opened != 1 {
		t.Fatalf("proven stager opened %d times, want one observation pass", opened)
	}
	rows := piecesJournalsFor(t, journal, created.ID)
	if len(rows) != 1 || rows[0].Pass.Attempt() != 0 || rows[0].Pass.SHA256() != sha256Hex(content) {
		t.Fatalf("journaled rows=%+v, want one attempt-0 observation pass with the body's digest", rows)
	}
	if rows[0].DriveRevisionID != journalRevision {
		t.Fatalf("journaled revision=%q, want the identity the previous worker recorded", rows[0].DriveRevisionID)
	}
}

// A reconciled completion (the provider found the session already complete —
// a revision ITS OWN journal pins — and read NO body byte) produces no pass:
// the executor records the pinned identity, journals a fresh observation
// pass, and — fatia 3/3 — closes the cycle from that journaled evidence.
func TestExecutePiecesModeReconciledCompletionJournalsFreshObservation(t *testing.T) {
	content := []byte("disposable pieces-mode reconciled completion")
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	origin := fixtureOrigin(int64(len(content)))
	in := torrentFixture("executor-pieces-reconciled")
	in.ContentSize = int64(len(content))
	in.Origin = &origin
	created, err := store.Create(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	// The reconciled object the previous worker created and journaled: the
	// revision the provider's own upload journal pins for the intent's key.
	objectID := "fixture-object-reconciled-1" // the fake's deterministic first reconciled id
	revision := "revision-reconciled-1"
	seedPiecesDriveRow(t, db, in, objectID, revision)

	provider := &piecesDriveFake{UploadProvider: newFixturePublisher(), db: db}
	p := provider.UploadProvider.(*fixturePublisher)
	p.mu.Lock()
	p.reconcileNext = true
	p.reconcileVersion = revision
	p.reconcileData = append([]byte(nil), content...)
	p.mu.Unlock()
	stager := &provenFixtureStager{open: bytesBody(content)}
	executor := &Executor{Store: store, Node: nodeLeaseForIntent(t, store.db, created.ID), Provider: provider, Stager: &fixtureStager{path: "/disposable/never-opened.bin"},
		ObservedStager: stager, ObservedDigests: journal, Authorizer: &piecesAuthorizer{}, LeaseTTL: time.Minute}

	got, err := executor.Execute(context.Background(), created.OwnerID, created.ID, "worker-pieces-reconciled")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got.State != RemoteVerified || got.Verification == nil || got.Verification.Method != EvidenceObservedFullReadV1 || got.Verification.Digest != sha256Hex(content) {
		t.Fatalf("state=%s verification=%+v", got.State, got.Verification)
	}
	if got.Remote == nil || got.Remote.Version != revision || got.Remote.ObjectID != objectID {
		t.Fatalf("remote=%+v, want the reconciled pinned identity", got.Remote)
	}
	if len(stager.bodies) != 2 {
		t.Fatalf("bodies=%d, want the unread upload body plus the observation pass", len(stager.bodies))
	}
	if stager.bodies[0].off != 0 || !stager.bodies[0].closed {
		t.Fatalf("upload body off=%d closed=%v, want it closed unread (the provider read nothing)", stager.bodies[0].off, stager.bodies[0].closed)
	}
	if stager.bodies[1].off != int64(len(content)) {
		t.Fatalf("observation body off=%d, want one full pass", stager.bodies[1].off)
	}
	rows := piecesJournalsFor(t, journal, created.ID)
	if len(rows) != 1 || rows[0].Pass.Attempt() != 0 || rows[0].Pass.SHA256() != sha256Hex(content) {
		t.Fatalf("journaled rows=%+v, want the fresh observation pass as attempt 0", rows)
	}
	if rows[0].DriveRevisionID != revision {
		t.Fatalf("journaled revision=%q, want the reconciled revision", rows[0].DriveRevisionID)
	}
}

// A restart from byte zero is a NEW attempt: only the attempt that ended
// cleanly journals evidence, under its own attempt counter.
func TestExecutePiecesModeRestartJournalsOnlyTheCleanAttempt(t *testing.T) {
	content := []byte("disposable pieces-mode restart after an expired provider session")
	_, executor, provider, _, _, created := piecesFixture(t, content, "executor-pieces-restart")
	provider.UploadProvider.(*fixturePublisher).restartFirstUpload = true
	ctx := context.Background()

	in, err := executor.Execute(ctx, created.OwnerID, created.ID, "worker-pieces-restart")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if in.State != RemoteVerified || in.Verification == nil || in.Verification.Method != EvidenceObservedFullReadV1 || in.Verification.Digest != sha256Hex(content) {
		t.Fatalf("state=%s verification=%+v", in.State, in.Verification)
	}
	if provider.restarts() != 1 {
		t.Fatalf("restarts=%d, want exactly one restart from byte zero", provider.restarts())
	}
	rows := piecesJournalsFor(t, executor.ObservedDigests, created.ID)
	if len(rows) != 1 || rows[0].Pass.Attempt() != 2 {
		t.Fatalf("journaled rows=%+v, want one row for attempt 2 only", rows)
	}
	if rows[0].Pass.SHA256() != sha256Hex(content) {
		t.Fatalf("journaled digest=%s, want the clean attempt's digest", rows[0].Pass.SHA256())
	}
}

// The body serving ANOTHER origin than the request's is refused before any
// byte is read or sent: the attempt is a terminal source mismatch, no upload
// happens, nothing is journaled, and the intent fails closed.
func TestExecutePiecesModeForeignOriginFailsClosedWithoutJournal(t *testing.T) {
	content := []byte("disposable pieces-mode foreign-origin refusal")
	store, executor, provider, stager, _, created := piecesFixture(t, content, "executor-pieces-foreign")
	other := fixtureOrigin(int64(len(content)))
	other.FileIndex++
	stager.open = func(int) *provenFixtureBody {
		return &provenFixtureBody{data: content, origin: other}
	}
	ctx := context.Background()

	if _, err := executor.Execute(ctx, created.OwnerID, created.ID, "worker-pieces-foreign"); !errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("err=%v, want ErrSourceMismatch before any provider I/O", err)
	}
	after, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != Failed {
		t.Fatalf("state=%s, want failed (a proven origin mismatch is terminal)", after.State)
	}
	if uploads, _, _ := provider.counts(); uploads != 0 {
		t.Fatalf("uploads=%d, want the provider untouched", uploads)
	}
	if rows := piecesJournalsFor(t, executor.ObservedDigests, created.ID); len(rows) != 0 {
		t.Fatalf("journal rows=%d after a foreign-origin refusal, want none", len(rows))
	}
}

// A source that dies mid-pass leaves no evidence and a resumable intent: the
// provider's success is never taken alone, and a later Execute journals the
// clean pass it finally gets.
func TestExecutePiecesModeSourceFailureIsResumableAndNextCleanPassIsJournaled(t *testing.T) {
	content := []byte("disposable pieces-mode source dying mid-pass")
	store, executor, _, stager, _, created := piecesFixture(t, content, "executor-pieces-dying")
	stager.open = func(attempt int) *provenFixtureBody {
		if attempt == 1 {
			return &provenFixtureBody{data: content, origin: fixtureOrigin(int64(len(content))), readErrAt: int64(len(content) / 2), readErr: errFixtureStall}
		}
		return &provenFixtureBody{data: content, origin: fixtureOrigin(int64(len(content)))}
	}
	ctx := context.Background()

	if _, err := executor.Execute(ctx, created.OwnerID, created.ID, "worker-pieces-dying"); err == nil {
		t.Fatal("Execute over a source that died mid-pass must fail")
	}
	after, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != Publishing {
		t.Fatalf("state=%s after a source failure, want resumable publishing", after.State)
	}
	if rows := piecesJournalsFor(t, executor.ObservedDigests, created.ID); len(rows) != 0 {
		t.Fatalf("journal rows=%d after a failed pass, want none", len(rows))
	}

	in, err := executor.Execute(ctx, created.OwnerID, created.ID, "worker-pieces-retry")
	if err != nil {
		t.Fatalf("retry Execute: %v", err)
	}
	if in.State != RemoteVerified || in.Verification == nil || in.Verification.Method != EvidenceObservedFullReadV1 || in.Verification.Digest != sha256Hex(content) {
		t.Fatalf("retry state=%s verification=%+v", in.State, in.Verification)
	}
	rows := piecesJournalsFor(t, executor.ObservedDigests, created.ID)
	if len(rows) != 1 || rows[0].Pass.Attempt() != 1 || rows[0].Pass.SHA256() != sha256Hex(content) {
		t.Fatalf("journaled rows=%+v, want the clean attempt's evidence", rows)
	}
}

// A provider operation found by the canonical key WITHOUT a captured revision
// is still only an identity: the executor resolves the revision through an
// account-scoped lookup, records it, journals the observation pass — the
// journaled digest binds to THAT revision, and fatia 3/3 closes the cycle
// from it (remote_verified).
func TestExecutePiecesModeLookupWithoutRevisionResolvesVersionBeforeJournaling(t *testing.T) {
	content := []byte("disposable pieces-mode lookup without a captured revision")
	_, executor, provider, _, _, created := piecesFixture(t, content, "executor-pieces-noversion")
	// A previous worker's create whose response was lost before the adapter
	// could pin a revision: the key exists, the metadata knows the version.
	p := provider.UploadProvider.(*fixturePublisher)
	objectID := "fixture-object-recovered"
	rev := "revision-recovered-1"
	p.mu.Lock()
	p.byKey[providerKey(created.TargetAccountID, created.DestinationID, providerOperationKey(created))] =
		RemoteObject{AccountID: created.TargetAccountID, ObjectID: objectID}
	p.byObject[created.TargetAccountID+"\x00"+objectID] = fixtureRemote{
		metadata: publicationverify.Metadata{AccountID: created.TargetAccountID, ObjectID: objectID, Version: rev, Size: int64(len(content))},
		data:     append([]byte(nil), content...)}
	p.mu.Unlock()
	seedPiecesDriveRow(t, provider.db, created, objectID, rev)
	ctx := context.Background()

	in, err := executor.Execute(ctx, created.OwnerID, created.ID, "worker-pieces-noversion")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if in.State != RemoteVerified || in.Verification == nil || in.Verification.Method != EvidenceObservedFullReadV1 || in.Verification.Digest != sha256Hex(content) {
		t.Fatalf("state=%s verification=%+v", in.State, in.Verification)
	}
	if in.Remote == nil || in.Remote.Version != rev {
		t.Fatalf("remote=%+v, want the resolved revision", in.Remote)
	}
	if uploads, _, _ := provider.counts(); uploads != 0 {
		t.Fatalf("uploads=%d, want the recovery to reuse the found object", uploads)
	}
	rows := piecesJournalsFor(t, executor.ObservedDigests, created.ID)
	if len(rows) != 1 || rows[0].Pass.Attempt() != 0 || rows[0].DriveRevisionID != rev {
		t.Fatalf("journaled rows=%+v, want one attempt-0 pass bound to the resolved revision", rows)
	}
}

// The journal refuses a digest whose revision the Drive journal does not pin
// (the fake skipped the 0013 write): the executor surfaces the failure — it
// does not swallow the evidence gap — and the intent stays resumable with no
// journal row.
func TestExecutePiecesModeUnpinnedRevisionRefusesTheDigest(t *testing.T) {
	content := []byte("disposable pieces-mode digest without a pinned revision")
	store, executor, provider, _, _, created := piecesFixture(t, content, "executor-pieces-unpinned")
	provider.skipJournal = true // the adapter never captured the revision
	ctx := context.Background()

	if _, err := executor.Execute(ctx, created.OwnerID, created.ID, "worker-pieces-unpinned"); err == nil {
		t.Fatal("Execute must not accept a digest the Drive journal cannot pin")
	}
	after, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != RemoteCreated || after.Verification != nil {
		t.Fatalf("state=%s verification=%+v, want resumable remote_created", after.State, after.Verification)
	}
	if rows := piecesJournalsFor(t, executor.ObservedDigests, created.ID); len(rows) != 0 {
		t.Fatalf("journal rows=%d, want the unpinned digest refused", len(rows))
	}
}

// Without the pieces machinery (no proven stager or no journal store) the
// executor keeps refusing a pieces intent before the claim and before any
// I/O — the documented pre-slice behaviour, unchanged when the executor is
// only half configured.
func TestExecutePiecesModeHalfConfiguredStillRefusesBeforeClaimOrIO(t *testing.T) {
	content := []byte("disposable pieces-mode half-configured executor")
	store, executor, provider, stager, _, created := piecesFixture(t, content, "executor-pieces-half")
	ctx := context.Background()

	for name, mutate := range map[string]func(*Executor){
		"no proven stager": func(e *Executor) { e.ObservedStager = nil },
		"no journal store": func(e *Executor) { e.ObservedDigests = nil },
		"nothing pieces":   func(e *Executor) { e.ObservedStager, e.ObservedDigests = nil, nil },
	} {
		t.Run(name, func(t *testing.T) {
			half := *executor
			mutate(&half)
			before, err := store.Get(ctx, created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := half.Execute(ctx, created.OwnerID, created.ID, "worker-pieces-half"); !errors.Is(err, ErrVerificationBlocked) {
				t.Fatalf("err=%v, want ErrVerificationBlocked before claim or I/O", err)
			}
			after, err := store.Get(ctx, created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if after.State != Staged || after.Revision != before.Revision || after.Lease != nil {
				t.Fatalf("half-configured execution mutated the intent: before=%+v after=%+v", before, after)
			}
			if uploads, keyLookups, _ := provider.counts(); uploads != 0 || keyLookups != 0 {
				t.Fatalf("provider contacted on a half-configured execution")
			}
			if opened := len(stager.bodies); opened != 0 {
				t.Fatalf("proven stager opened on a half-configured execution")
			}
		})
	}
}

// Lease expiry while a proven-body upload is in flight (mirrors
// TestExecutorTakeoverCancelsInFlightUploadAndBlocksStaleWorker for the
// pieces cycle): the upload itself completes (one attempt, no retry), but
// every leased commit that follows fails the CAS on the expired lease — the
// observed digest is journaled NOWHERE, the intent does not advance, and the
// stale worker's release is the only cleanup left. The lease ends up
// RELEASED by Execute's deferred cleanup: the keeper holds the current
// revision (renewal kept it current until expiry), so the deferred Release's
// revision CAS still matches even though the expiry has passed.
func TestExecutePiecesModeLeaseExpiredDuringUploadJournalsNothingAndDoesNotRetry(t *testing.T) {
	content := []byte("disposable pieces-mode lease expiring under the upload")
	store, executor, provider, _, _, created := piecesFixture(t, content, "executor-pieces-expiry")
	executor.LeaseTTL = 2 * time.Second
	fixture := provider.UploadProvider.(*fixturePublisher)
	fixture.uploadGate = make(chan struct{})
	// Determinism (option (a) of the review): the gate HOLDS until close — it
	// ignores ctx.Done(). Otherwise a renewal tick landing between the expiry
	// UPDATE below and the close would cancel the context and ABORT the
	// upload, and the test would pass through the cancellation path (lease
	// lost via renewal failure) instead of the one it pins: the upload
	// COMPLETES cleanly and the expired lease rejects only the commits after
	// it. Option (b) (a TTL long enough to never renew) was rejected: it
	// would leave the claimed-lease heartbeats unobserved in the very test
	// about lease lifetime, and the assertion "renewals == 0" could not be
	// observed through the public surface without coupling the test to the
	// keeper's tick arithmetic. With the hold, BOTH interleavings yield the
	// same observable outcome (ErrLeaseLost from the lease machinery, one
	// completed upload, nothing journaled), so the test is deterministic
	// regardless of when the tick fires.
	fixture.gateHoldsUntilClosed = true
	fixture.uploadStarted = make(chan struct{})
	fixture.mu.Lock()
	started := fixture.uploadStarted
	fixture.mu.Unlock()
	ctx := context.Background()
	before, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}

	type outcome struct {
		in  Intent
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		got, err := executor.Execute(ctx, created.OwnerID, created.ID, "worker-expired")
		done <- outcome{in: got, err: err}
	}()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("upload never started")
	}
	// Expire the lease UNDER the in-flight upload, then let it finish: the
	// attempt runs to a clean completion, but no commit may land afterwards.
	if _, err := store.db.ExecContext(ctx, `UPDATE publication_intents SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, created.ID); err != nil {
		t.Fatal(err)
	}
	close(fixture.uploadGate)
	var out outcome
	select {
	case out = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("Execute never returned after the lease expired")
	}
	if !errors.Is(out.err, ErrLeaseLost) {
		t.Fatalf("Execute err=%v, want ErrLeaseLost from the expired lease", out.err)
	}
	if uploads, _, _ := provider.counts(); uploads != 1 {
		t.Fatalf("uploads=%d, want exactly the one in-flight attempt (no retry on a lost lease)", uploads)
	}
	if rows := piecesJournalsFor(t, executor.ObservedDigests, created.ID); len(rows) != 0 {
		t.Fatalf("journal rows=%d after a lost lease, want nothing journaled", len(rows))
	}
	after, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The intent did not advance: no identity commit landed. The revision
	// moved only through claim + renewal + StartPublishing + the deferred
	// release.
	if after.State != Publishing || after.Remote != nil {
		t.Fatalf("state=%s remote=%+v, want resumable publishing with no identity", after.State, after.Remote)
	}
	if after.Revision != before.Revision+4 {
		t.Fatalf("revision=%d, want %d (claim + renewal + StartPublishing + deferred release only)", after.Revision, before.Revision+4)
	}
	// The deferred cleanup RELEASED the lease (the keeper's revision was
	// current; Release's CAS does not test expiry): assert the release, not a
	// held lease.
	if after.Lease != nil {
		t.Fatalf("lease=%+v left held after Execute's deferred cleanup", after.Lease)
	}
}
