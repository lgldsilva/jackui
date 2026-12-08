package publicationdrive

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// The lost-acknowledgement recovery in the torrent_v1_pieces (observed) cycle:
// the previous worker's session completed on Drive but no revision reached
// the journal. The retry streams the proven body again into an update
// session; the observed pass is complete (the whole body was read), its
// digest is journaled against the NEW revision, which is pinned, read back
// and closed remote_verified. The prior revision is never journaled, pinned
// or read back.
func TestExecutorPiecesCycleRecoversALostAcknowledgement(t *testing.T) {
	content := bytes.Repeat([]byte("observed lost ack, "), 96)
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
	fake.probeComplete = true // the previous session finished on Drive
	ctx := context.Background()
	origin := driveObservedRequest(int64(len(content))).Origin
	created, err := intents.Create(ctx, publicationintent.Intent{
		ID: "intent-observed-lost-ack", IdempotencyKey: "client-key-observed-lost-ack", OwnerID: 7,
		SourceNodeID: "node-pieces", SourcePath: "/disposable/staging/part-b.bin",
		AssetID: "asset-logical-1", AssetVersion: "local-version-1",
		DestinationID: "folder-id", TargetAccountID: driveAccount,
		ContentSize: int64(len(content)), DigestAlgorithm: "sha256", ContentDigest: sha256HexPub(content),
		EvidenceMode: publicationintent.EvidenceTorrentV1Pieces, Origin: &origin,
	})
	if err != nil {
		t.Fatal(err)
	}
	// What the previous worker journaled: the file id and the session, no
	// revision (its acknowledgement was lost).
	key := "publication-intent:" + created.ID
	sealer := &SQLStateStore{key: []byte("0123456789abcdef0123456789abcdef")}
	ciphertext, err := sealer.encrypt(driveAccount, "folder-id", key, "folder-id", provider.UploadURL[:len(provider.UploadURL)-len("/upload")]+"/session/opaque")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO publication_drive_uploads(account_id,destination_id,idempotency_key,drive_file_id,drive_folder_id,drive_id,revision_id,fencing_token,resumable_session_ciphertext) VALUES($1,$2,$3,'pregenerated-file-id','folder-id','','',1,$4)`,
		driveAccount, "folder-id", key, ciphertext); err != nil {
		t.Fatal(err)
	}
	executor := &publicationintent.Executor{Store: intents, Provider: provider, Stager: &neverOpenSnapshotStager{t: t},
		ObservedStager: stager, ObservedDigests: journal, Authorizer: allowAuthorizer{}, LeaseTTL: time.Minute,
		Node: nodeLeaseOf(t, db, "node-pieces")}

	got, err := executor.Execute(ctx, created.OwnerID, created.ID, "worker-observed-lost-ack")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got.State != publicationintent.RemoteVerified || got.Remote == nil || got.Remote.Version != observedRecoveredRev {
		t.Fatalf("state=%s remote=%+v, want remote_verified at %s", got.State, got.Remote, observedRecoveredRev)
	}
	if got.Verification == nil || got.Verification.Method != publicationintent.EvidenceObservedFullReadV1 || got.Verification.Digest != sha256HexPub(content) {
		t.Fatalf("verification=%+v, want the observed full read of the body's digest", got.Verification)
	}
	rows, err := journal.ForIntent(ctx, created.ID)
	if err != nil || len(rows) != 1 || rows[0].DriveRevisionID != observedRecoveredRev || rows[0].Pass.SHA256() != sha256HexPub(content) {
		t.Fatalf("journal rows=%+v err=%v, want one pass bound to the new revision", rows, err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.updatePUTs != 1 || !fake.recoveredPinned || fake.pinned || fake.dataPUTs != 0 {
		t.Fatalf("updatePUTs=%d recoveredPinned=%t priorPinned=%t dataPUTs=%d, want one update upload, only the new revision pinned", fake.updatePUTs, fake.recoveredPinned, fake.pinned, fake.dataPUTs)
	}
}
