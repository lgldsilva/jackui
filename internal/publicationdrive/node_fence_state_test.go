package publicationdrive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/nodelease"
	"github.com/lgldsilva/jackui/internal/publicationfence"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// The Drive upload journal pins the revision the intent will later be
// verified against (first write wins), so a node instance that was taken over
// must not write it either, even while its fencing token and intent lease
// still look current.
func TestSQLStateStoreSaveAfterNodeTakeoverIsFenced(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	ctx := context.Background()
	store, err := NewSQLStateStore(db, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	journal, err := publicationintent.NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("content"))
	intent, err := journal.Create(ctx, publicationintent.Intent{ID: "fenced-save", IdempotencyKey: "client", SourceNodeID: "node",
		SourcePath: "/staging/source", AssetID: "asset", AssetVersion: "version", DestinationID: "dest", TargetAccountID: "acct",
		ContentSize: 7, DigestAlgorithm: "sha256", ContentDigest: hex.EncodeToString(digest[:])})
	if err != nil {
		t.Fatal(err)
	}
	old := nodeLeaseOf(t, db, "node")
	claimed, err := journal.Claim(ctx, intent.ID, old, "worker-fenced-save", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	started, err := journal.StartPublishing(ctx, *claimed.Lease)
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := nodelease.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := nodes.Release(ctx, old); err != nil {
		t.Fatal(err)
	}
	if _, err := nodes.Acquire(ctx, "node", time.Minute); err != nil {
		t.Fatal(err)
	}
	fenced := publicationfence.WithToken(ctx, started.FencingToken)
	state := UploadState{FileID: "file-1", FolderID: "folder-1", DriveID: "drive-1", RevisionID: "revision-of-the-stale-instance"}
	err = store.Save(fenced, "acct", "dest", "publication-intent:"+intent.ID, state)
	if !errors.Is(err, publicationintent.ErrLeaseLost) || !errors.Is(err, nodelease.ErrLeaseLost) {
		t.Fatalf("Save after node takeover err=%v, want the node fence (ErrLeaseLost + nodelease.ErrLeaseLost)", err)
	}
	var rows int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM publication_drive_uploads`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("fenced Save journaled %d row(s), want none (it would pin the stale revision)", rows)
	}
	after, err := journal.Get(ctx, intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Revision != started.Revision {
		t.Fatalf("fenced Save moved the intent revision %d→%d", started.Revision, after.Revision)
	}
}
