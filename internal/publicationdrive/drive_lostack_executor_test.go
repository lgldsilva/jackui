package publicationdrive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// The composition (handoff decision 10): the real executor, the real Drive
// adapter and both PostgreSQL journals, after a previous worker's upload
// completed on Drive but its acknowledgement never reached the journal (no
// revision recorded, session gone). The retry must not fail for good and must
// not adopt the head: it uploads the body as a new revision, journals that
// revision, pins it, reads it back exactly and ends remote_verified on it.
func TestExecutorRecoversALostAcknowledgementWithANewRevision(t *testing.T) {
	content := []byte("bytes Drive stored before the acknowledgement was lost")
	db := dbtest.NewIsolatedDB(t)
	journal, err := publicationintent.NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	driveState, err := NewSQLStateStore(db, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	d := newExecutorDrive(t, content)
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "staged.bin")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	created, err := journal.Create(ctx, publicationintent.Intent{
		ID: "drive-executor-intent", IdempotencyKey: "client-key-executor", OwnerID: 0,
		SourceNodeID: "node", SourcePath: path, AssetID: "asset", AssetVersion: "version",
		DestinationID: executorDest, TargetAccountID: executorAccount,
		ContentSize: int64(len(content)), DigestAlgorithm: "sha256", ContentDigest: hex.EncodeToString(sum[:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	seedDriveJournalRevision(t, db, executorAccount, executorDest, created.ID, d.srv.URL+"/session/executor", "")
	executor := &publicationintent.Executor{Store: journal, Provider: d.provider(driveState), Stager: &fileSnapshotStager{path: path},
		Authorizer: allowAuthorizer{}, LeaseTTL: time.Minute, SnapshotDir: t.TempDir(), Node: nodeLeaseOf(t, db, "node")}

	in, err := executor.Execute(ctx, 0, created.ID, "worker-recover")
	if err != nil {
		t.Fatalf("Execute: %v (events %v)", err, d.snapshotEvents())
	}
	if in.State != publicationintent.RemoteVerified || in.Remote == nil || in.Remote.ObjectID != executorFile || in.Remote.Version != executorRecoveredRev {
		t.Fatalf("state=%s remote=%+v, want %s verified at the new revision %s", in.State, in.Remote, executorFile, executorRecoveredRev)
	}
	if in.Verification == nil || in.Verification.Digest != hex.EncodeToString(sum[:]) {
		t.Fatalf("verification=%+v, want the exact read of the manifest digest", in.Verification)
	}
	events := d.snapshotEvents()
	for _, forbidden := range []string{"revision:patch:" + executorRev, "generateIds", "session:DATA-PUT"} {
		if slices.Contains(events, forbidden) {
			t.Fatalf("forbidden %q in %v: the unproven revision was pinned or a new file was made", forbidden, events)
		}
	}
	for _, e := range events {
		if strings.HasPrefix(e, "unexpected") || strings.HasPrefix(e, "unauthorized") {
			t.Fatalf("unexpected request %q in %v", e, events)
		}
	}
	upd, put, pin := slices.Index(events, "update:initiate"), slices.Index(events, "update:DATA-PUT"), slices.Index(events, "revision:patch:"+executorRecoveredRev)
	if upd < 0 || put < upd || pin < put || slices.Index(events, "revision:media") < pin {
		t.Fatalf("events=%v, want update session → data PUT → pin of the new revision → exact readback", events)
	}
	if n := atomic.LoadInt64(&d.bodyBytes); n != int64(len(content)) {
		t.Fatalf("body bytes sent=%d, want the whole body once", n)
	}
	state, err := driveState.Load(ctx, executorAccount, executorDest, "publication-intent:"+created.ID)
	if err != nil || state.RevisionID != executorRecoveredRev || state.SessionURL != d.srv.URL+"/session/update" {
		t.Fatalf("drive journal=%+v err=%v, want the new revision and the update session", state, err)
	}
}
