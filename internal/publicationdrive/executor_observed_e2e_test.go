package publicationdrive

// FATIA 3/3 — the observed cycle through the REAL Drive adapter over a fake
// Drive, with every journal in disposable PostgreSQL: the Executor's
// torrent_v1_pieces cycle (Upload → RecordRemoteCreated → ObservedDigestStore.
// Record → readback → RecordObservedVerification) against the adapter whose
// OWN upload journal row (0013, written by the SQL state store right after
// the transfer) is what the digest journal's revision-pinning check reads.
// The cycle now ENDS at remote_verified: the exact journaled revision is read
// back in full (the fake serves it over alt=media), the readback verdict is
// checked field-by-field against the journal, and the durable close records
// the journaled evidence — the revision stays pinned (keepForever) for the
// readback to be honest about exactly which bytes were verified.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// neverOpenSnapshotStager proves the pieces cycle never touches the snapshot
// path: the executor requires a Stager; this one fails the test if opened.
type neverOpenSnapshotStager struct{ t *testing.T }

func (s *neverOpenSnapshotStager) Open(context.Context, string, string, string, string) (io.ReadCloser, error) {
	s.t.Fatal("the pieces cycle opened the snapshot stager")
	return nil, nil
}

func TestExecutorPiecesCycleThroughDriveAdapterJournalsAndEndsAtRemoteVerified(t *testing.T) {
	content := bytes.Repeat([]byte("drive-adapter observed cycle, "), 96)
	db := dbtest.NewIsolatedDB(t)
	intents, err := publicationintent.NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := publicationintent.NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	driveState, err := NewSQLStateStore(db, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	provider, fake, stager := newFakeDriveProvider(t, content, nil)
	provider.State = driveState // journal the revision in SQL, like production
	ctx := context.Background()

	origin := driveObservedRequest(int64(len(content))).Origin
	in := publicationintent.Intent{
		ID: "intent-drive-executor-observed", IdempotencyKey: "client-key-drive-executor-observed", OwnerID: 7,
		SourceNodeID: "node-pieces", SourcePath: "/disposable/staging/part-b.bin",
		AssetID: "asset-logical-1", AssetVersion: "local-version-1",
		DestinationID: "folder-id", TargetAccountID: driveAccount,
		ContentSize: int64(len(content)), DigestAlgorithm: "sha256",
		// The METAINFO digest (an admission artifact): a valid digest is
		// required at admission, but the observed cycle never holds the upload
		// against it.
		ContentDigest: sha256HexPub(content),
		EvidenceMode:  publicationintent.EvidenceTorrentV1Pieces,
		Origin:        &origin,
	}
	created, err := intents.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	executor := &publicationintent.Executor{
		Store: intents, Provider: provider,
		Stager:         &neverOpenSnapshotStager{t: t},
		ObservedStager: stager, ObservedDigests: journal,
		Authorizer: allowAuthorizer{}, LeaseTTL: time.Minute,
		Node: nodeLeaseOf(t, db, "node-pieces"),
	}

	got, err := executor.Execute(ctx, created.OwnerID, created.ID, "worker-observed-e2e")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got.State != publicationintent.RemoteVerified {
		t.Fatalf("state=%s, want the cycle to END at remote_verified", got.State)
	}
	if got.Remote == nil || got.Remote.ObjectID != "pregenerated-file-id" || got.Remote.Version != driveRevision {
		t.Fatalf("remote=%+v, want the adapter-created identity with the revision Drive reported", got.Remote)
	}
	// The durable verification records the JOURNALED evidence, never the
	// metainfo digest and never Drive's head answer.
	if got.Verification == nil || got.Verification.Method != publicationintent.EvidenceObservedFullReadV1 ||
		got.Verification.Algorithm != "sha256" || got.Verification.Digest != sha256HexPub(content) {
		t.Fatalf("verification=%+v, want the observed_sha256_full_read_v1 close with the journaled digest", got.Verification)
	}
	// (This fixture's admission digest IS the body's digest, so the
	// metainfo-vs-journal distinction is asserted in the store-level tests,
	// where they differ; here the journaled origin of the recorded evidence
	// is proven by the journal row identity below.)
	if got.Observed == nil || got.Observed.DriveRevisionID != driveRevision || got.Observed.Digest != sha256HexPub(content) {
		t.Fatalf("observed=%+v, want the journaled revision %q with the body's digest", got.Observed, driveRevision)
	}

	// The journaled evidence: one complete pass, attempt 1, the body's own
	// digest, bound to the revision the ADAPTER journaled in SQL.
	rows, err := journal.ForIntent(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	if len(rows) != 1 || rows[0].Pass.Attempt() != 1 || rows[0].Pass.SHA256() != hex.EncodeToString(sum[:]) {
		t.Fatalf("journal rows=%+v, want one attempt-1 pass with the body's digest", rows)
	}
	if rows[0].DriveRevisionID != driveRevision || rows[0].IdempotencyKey != created.IdempotencyKey {
		t.Fatalf("journal identity=(rev %q key %q), want the adapter-journaled revision and the intent's client key", rows[0].DriveRevisionID, rows[0].IdempotencyKey)
	}
	var pinnedRevision string
	if err := db.QueryRowContext(ctx, `SELECT revision_id FROM publication_drive_uploads
	 WHERE account_id=$1 AND destination_id=$2 AND idempotency_key=$3`,
		driveAccount, created.DestinationID, "publication-intent:"+created.ID).Scan(&pinnedRevision); err != nil {
		t.Fatal(err)
	}
	if pinnedRevision != driveRevision {
		t.Fatalf("adapter journal revision=%q, want %q", pinnedRevision, driveRevision)
	}

	// The readback reads from the PROVIDER, never from the staging source:
	// exactly the upload pass reached the stager.
	if bodies := len(stager.bodies); bodies != 1 {
		t.Fatalf("bodies=%d, want exactly the upload pass (the readback is provider-side)", bodies)
	}

	// Idempotent resume: remote_verified is terminal — no second upload, no
	// second journal row, no re-verification.
	got2, err := executor.Execute(ctx, created.OwnerID, created.ID, "worker-observed-resume")
	if err != nil {
		t.Fatalf("resume Execute: %v", err)
	}
	if got2.State != publicationintent.RemoteVerified || got2.Verification == nil || got2.Verification.Digest != sha256HexPub(content) {
		t.Fatalf("resume state=%s verification=%+v, want the durable verification untouched", got2.State, got2.Verification)
	}
	if fake.dataPUTs != 1 {
		t.Fatalf("dataPUTs=%d after resume, want the original upload untouched", fake.dataPUTs)
	}
	// Method tally over the WHOLE cycle: exactly one PATCH (the adapter's own
	// revision pin after the transfer), no DELETE ever, and every non-GET was
	// this upload's POST (session initiation) or PUT (probe/data) — the
	// executor itself issued no write. The GETs now include the exact-version
	// readback of the pinned revision (metadata lookup + the alt=media full
	// read the verdict was proven against).
	fake.mu.Lock()
	tally := struct{ gets, posts, puts, patches, deletes, others int }{
		fake.gets, fake.posts, fake.puts, fake.patches, fake.deletes, fake.others}
	fake.mu.Unlock()
	// The readback read the pinned revision EXACTLY once (alt=media): one
	// full read proved the verdict, no more.
	fake.mu.Lock()
	mediaGets := fake.mediaGETs
	fake.mu.Unlock()
	if mediaGets != 1 {
		t.Fatalf("mediaGETs=%d, want exactly one alt=media full read of the pinned revision", mediaGets)
	}
	// 24 = 8 on the upload (about x4, generateIds, file x2, revision x1)
	// + 16 on the readback (Lookup before: 5, OpenVersion: 6
	// incl. the alt=media read, Lookup after: 5; physicalForObject and
	// checkAccount each issue their own /about). The resume adds ZERO. A
	// change here (e.g. caching whoami) must be decomposed against
	// fake.requests before the number is adjusted.
	if tally.gets != 24 {
		t.Fatalf("drive gets=%d, want 24 = 8 upload + 16 readback (two head Lookups around one OpenVersion), 0 on resume; decompose fake.requests before adjusting", tally.gets)
	}
	if tally.posts != 1 || tally.puts != 2 {
		t.Fatalf("drive posts=%d puts=%d, want exactly one POST (session initiation) and two PUTs (probe+data), nothing beyond the upload", tally.posts, tally.puts)
	}
	if tally.patches != 1 || tally.deletes != 0 || tally.others != 0 {
		t.Fatalf("drive patches=%d deletes=%d others=%d, want only the upload's revision pin, no deletes/extra writes", tally.patches, tally.deletes, tally.others)
	}
	if rows, err = journal.ForIntent(ctx, created.ID); err != nil || len(rows) != 1 {
		t.Fatalf("resume journal rows=%d err=%v, want the original evidence", len(rows), err)
	}
	if !strings.HasPrefix(fake.putRanges[len(fake.putRanges)-1], "bytes ") {
		t.Fatalf("putRanges=%v, want only this operation's data PUT", fake.putRanges)
	}
}

// sha256HexPub is the test's local hex helper (the publicationintent one is
// not exported).
func sha256HexPub(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// Compile-time: the executor's Stager field accepts the never-open stager.
var _ publicationintent.Stager = (*neverOpenSnapshotStager)(nil)
