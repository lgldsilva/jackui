package publicationdrive

// Negative compositions of the pieces cycle through the REAL Drive adapter:
// the store-level tests prove RecordObservedVerification's own guards, but
// only these prove that the EXECUTOR lets the provider readback decide
// whether the intent closes. Each one runs the whole cycle (upload → journal
// → readback) and asserts the intent never closes: no verification
// recorded, the journaled evidence intact, and no write beyond the original
// upload. It stays remote_created, except after a digest mismatch at the
// pinned revision, which fails it terminally.

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationverify"
)

type piecesE2E struct {
	intents  *publicationintent.Store
	journal  *publicationintent.ObservedDigestStore
	fake     *fakeDrive
	executor *publicationintent.Executor
	created  publicationintent.Intent
}

func newPiecesE2E(t *testing.T, content []byte, id string) piecesE2E {
	t.Helper()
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
	provider.State = driveState
	origin := driveObservedRequest(int64(len(content))).Origin
	created, err := intents.Create(context.Background(), publicationintent.Intent{
		ID: id, IdempotencyKey: "client-key-" + id, OwnerID: 7,
		SourceNodeID: "node-pieces", SourcePath: "/disposable/staging/part-b.bin",
		AssetID: "asset-logical-1", AssetVersion: "local-version-1",
		DestinationID: "folder-id", TargetAccountID: driveAccount,
		ContentSize: int64(len(content)), DigestAlgorithm: "sha256",
		ContentDigest: sha256HexPub(content),
		EvidenceMode:  publicationintent.EvidenceTorrentV1Pieces,
		Origin:        &origin,
	})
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
	return piecesE2E{intents: intents, journal: journal, fake: fake, executor: executor, created: created}
}

// assertHeldAtRemoteCreated checks the intent did NOT close: remote_created,
// no verification, exactly the one journaled pass bound to the upload's
// revision, and the upload itself untouched (one data PUT, no DELETE, only
// the adapter's own pin PATCH).
func (e piecesE2E) assertHeldAtRemoteCreated(t *testing.T, content []byte) {
	t.Helper()
	e.assertNotClosed(t, content, publicationintent.RemoteCreated)
}

// assertNotClosed is assertHeldAtRemoteCreated for any unverified state.
func (e piecesE2E) assertNotClosed(t *testing.T, content []byte, want publicationintent.State) {
	t.Helper()
	ctx := context.Background()
	in, err := e.intents.Get(ctx, e.created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if in.State != want || in.Verification != nil || in.Remote == nil {
		t.Fatalf("state=%s verification=%+v remote=%+v, want %s with nothing verified and the remote kept", in.State, in.Verification, in.Remote, want)
	}
	rows, err := e.journal.ForIntent(ctx, e.created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Pass.SHA256() != sha256HexPub(content) || rows[0].DriveRevisionID != driveRevision {
		t.Fatalf("journal rows=%+v, want the single upload pass bound to %q", rows, driveRevision)
	}
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	if e.fake.dataPUTs != 1 || e.fake.posts != 1 || e.fake.patches != 1 || e.fake.deletes != 0 || e.fake.others != 0 {
		t.Fatalf("dataPUTs=%d posts=%d patches=%d deletes=%d others=%d, want the original upload only",
			e.fake.dataPUTs, e.fake.posts, e.fake.patches, e.fake.deletes, e.fake.others)
	}
}

// The pinned revision Drive serves back does not hash to the journaled
// digest (same size, one byte flipped). The executor must refuse to close:
// the readback verdict, not the journal, decides WHETHER the intent closes.
// The revision is immutable, so the intent fails terminally and a resume
// neither closes it nor reads the revision again.
func TestExecutorPiecesCycleTamperedReadbackFailsWithoutClosing(t *testing.T) {
	content := bytes.Repeat([]byte("tampered readback must not close, "), 64)
	e := newPiecesE2E(t, content, "intent-drive-tampered-readback")
	tampered := append([]byte(nil), content...)
	tampered[len(tampered)/2] ^= 0xff
	e.fake.mu.Lock()
	e.fake.served = tampered
	e.fake.mu.Unlock()

	_, err := e.executor.Execute(context.Background(), e.created.OwnerID, e.created.ID, "worker-tampered")
	if !errors.Is(err, publicationverify.ErrDigestMismatch) {
		t.Fatalf("Execute err=%v, want ErrDigestMismatch from the exact-revision readback", err)
	}
	e.assertNotClosed(t, content, publicationintent.Failed)
	e.fake.mu.Lock()
	media := e.fake.mediaGETs
	e.fake.mu.Unlock()
	if media != 1 {
		t.Fatalf("mediaGETs=%d, want the one full read that produced the mismatch", media)
	}

	if _, err = e.executor.Execute(context.Background(), e.created.OwnerID, e.created.ID, "worker-tampered-resume"); err == nil {
		t.Fatal("resume of a failed intent succeeded")
	}
	e.assertNotClosed(t, content, publicationintent.Failed)
	e.fake.mu.Lock()
	media = e.fake.mediaGETs
	e.fake.mu.Unlock()
	if media != 1 {
		t.Fatalf("mediaGETs=%d after resume, want the revision never read again", media)
	}
}

// Decision 3 as it actually composes: after the adapter pinned the
// journaled revision, the SAME Drive file gets a newer head. The adapter's
// Lookup is head-based, so the readback refuses (adapter Lookup or
// verifier metadata check) BEFORE any byte is read — the head moves before
// Verify's first Lookup here — and the intent stays at remote_created. The property pinned
// here is "does not close, reads nothing, writes nothing". The error is
// ErrVersionMismatch when the new head is retained (with consistent
// file/revision sizes); a real edit by another client is not retained by
// default, and then the adapter's own Lookup refuses first with its
// "not retained" error — the subtests pin WHICH door refused. (The store-level transition alone
// would accept the journaled revision; the composed cycle does not reach it.)
func TestExecutorPiecesCycleHeadAdvancedOnSameObjectFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name         string
		keep         bool
		wantMismatch bool
	}{
		{"retained newer head", true, true},
		{"unretained newer head", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := bytes.Repeat([]byte("head advanced after the pin, "), 64)
			e := newPiecesE2E(t, content, "intent-drive-head-advanced")
			e.fake.mu.Lock()
			e.fake.headAdvanceTo = "revision-observed-2"
			e.fake.headAdvanceKeep = tc.keep
			e.fake.mu.Unlock()

			_, err := e.executor.Execute(context.Background(), e.created.OwnerID, e.created.ID, "worker-head-advanced")
			if err == nil {
				t.Fatal("Execute err=nil, want the readback (adapter Lookup or verifier metadata check) to refuse the advanced head")
			}
			if tc.wantMismatch && !errors.Is(err, publicationverify.ErrVersionMismatch) {
				t.Fatalf("Execute err=%v, want ErrVersionMismatch (retained head-based Lookup vs journaled revision)", err)
			}
			if !tc.wantMismatch && (errors.Is(err, publicationverify.ErrVersionMismatch) || !strings.Contains(err.Error(), "not retained")) {
				t.Fatalf("Execute err=%v, want the adapter Lookup's \"not retained\" refusal, not a version comparison", err)
			}
			// Both doors require the adapter to have asked for the newer
			// head's revision metadata. (The log records before routing, so
			// this does not catch a 404; the error assertions above do —
			// each refusal needs a 200 with the matching keepForever.)
			if !e.fake.requested(t, "GET /files/pregenerated-file-id/revisions/revision-observed-2") {
				t.Fatal("the newer head's revision metadata was never requested")
			}
			// "Reads nothing" covers ANY revision, not only the journaled
			// one mediaGETs counts.
			if e.fake.requested(t, "GET /files/pregenerated-file-id/revisions/revision-observed-2alt=media") {
				t.Fatal("the newer head's bytes were read")
			}
			e.assertHeldAtRemoteCreated(t, content)
			e.fake.mu.Lock()
			media := e.fake.mediaGETs
			e.fake.mu.Unlock()
			if media != 0 {
				t.Fatalf("mediaGETs=%d, want no byte read once the metadata check refused", media)
			}
		})
	}
}

// requested reports whether the fake answered a request whose logged
// "METHOD path+query" starts with prefix.
func (f *fakeDrive) requested(t *testing.T, prefix string) bool {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.requests {
		if strings.HasPrefix(r, prefix) {
			return true
		}
	}
	return false
}
