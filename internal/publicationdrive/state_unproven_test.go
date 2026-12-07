package publicationdrive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationfence"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// The head a recovery found BEFORE its update (the unproven revision) is
// journaled with the update session, so an attempt that resumes that
// session later still refuses a completion naming it; a later save that
// does not carry it never erases it.
func TestSQLStateStoreKeepsTheUnprovenHead(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewSQLStateStore(db, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	journal, err := publicationintent.NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("content"))
	intent, err := journal.Create(ctx, publicationintent.Intent{ID: "drive-unproven-intent", IdempotencyKey: "client", SourceNodeID: "node", SourcePath: "/staging/source", AssetID: "asset", AssetVersion: "version", DestinationID: "folder", TargetAccountID: "acct", ContentSize: 7, DigestAlgorithm: "sha256", ContentDigest: hex.EncodeToString(digest[:])})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := journal.Claim(ctx, intent.ID, nodeLeaseOf(t, db, "node"), "worker", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err = journal.StartPublishing(ctx, *claimed.Lease)
	if err != nil {
		t.Fatal(err)
	}
	fenced := publicationfence.WithToken(ctx, claimed.Lease.FencingToken)
	key := "publication-intent:" + intent.ID
	state := UploadState{FileID: "generated-id", FolderID: "folder-id", SessionURL: "https://upload.example.invalid/session/update", UnprovenHead: "revision-unproven"}
	if err := store.Save(fenced, "acct", "folder", key, state); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Load(ctx, "acct", "folder", key); err != nil || got.UnprovenHead != "revision-unproven" {
		t.Fatalf("loaded %+v err=%v, want the unproven head kept", got, err)
	}
	state.UnprovenHead, state.RevisionID = "", "revision-new"
	if err := store.Save(fenced, "acct", "folder", key, state); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Load(ctx, "acct", "folder", key); err != nil || got.UnprovenHead != "revision-unproven" || got.RevisionID != "revision-new" {
		t.Fatalf("loaded %+v err=%v, want the unproven head never erased", got, err)
	}
}
