package publicationdrive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationfence"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

func TestSessionCiphertextBindsContextAndUsesExternalKey(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	store, err := NewSQLStateStore(nil, key)
	if err == nil || store != nil {
		t.Fatal("SQL store must require a database")
	}
	store = &SQLStateStore{key: key}
	secret := "https://upload.example.invalid/session/private-token"
	ciphertext, err := store.encrypt("account", "folder", "idempotency", "folder-id", secret)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ciphertext, "private-token") {
		t.Fatal("session bearer URI was stored in plaintext")
	}
	got, err := store.decrypt("account", "folder", "idempotency", "folder-id", ciphertext)
	if err != nil || got != secret {
		t.Fatalf("decrypted=%q err=%v", got, err)
	}
	if _, err := store.decrypt("another-account", "folder", "idempotency", "folder-id", ciphertext); err == nil {
		t.Fatal("ciphertext accepted under different associated identity")
	}
	if _, err := store.decrypt("account", "folder", "idempotency", "another-folder", ciphertext); err == nil {
		t.Fatal("session ciphertext accepted for a different physical folder")
	}
	wrong := &SQLStateStore{key: []byte("abcdef0123456789abcdef0123456789")}
	if _, err := wrong.decrypt("account", "folder", "idempotency", "folder-id", ciphertext); err == nil {
		t.Fatal("ciphertext decrypted with wrong at-rest key")
	}
}

func TestSQLStateStorePersistsEncryptedResumableSession(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	key := []byte("0123456789abcdef0123456789abcdef")
	store, err := NewSQLStateStore(db, key)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	journal, err := publicationintent.NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	content := []byte("content")
	digest := sha256.Sum256(content)
	intent, err := journal.Create(ctx, publicationintent.Intent{ID: "drive-state-intent", IdempotencyKey: "client", OwnerID: 0, SourceNodeID: "node", SourcePath: "/staging/source", AssetID: "asset", AssetVersion: "version", DestinationID: "folder", TargetAccountID: "acct", ContentSize: int64(len(content)), DigestAlgorithm: "sha256", ContentDigest: hex.EncodeToString(digest[:])})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := journal.Claim(ctx, intent.ID, nodeLeaseOf(t, db, "node"), "drive-state-worker-one", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err = journal.StartPublishing(ctx, *claimed.Lease)
	if err != nil {
		t.Fatal(err)
	}
	fence := claimed.Lease.FencingToken
	providerKey := "publication-intent:" + intent.ID
	state := UploadState{FileID: "generated-id", FolderID: "folder-id", SessionURL: "https://upload.example.invalid/session/sensitive-token"}
	fencedCtx := publicationfence.WithToken(ctx, fence)
	if err := store.Save(fencedCtx, "acct", "folder", providerKey, state); err != nil {
		t.Fatal(err)
	}
	var ciphertext string
	if err := db.QueryRowContext(ctx, `SELECT resumable_session_ciphertext FROM publication_drive_uploads WHERE account_id='acct'`).Scan(&ciphertext); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ciphertext, "sensitive-token") {
		t.Fatal("session URL persisted in plaintext")
	}
	reloaded, err := NewSQLStateStore(db, key)
	if err != nil {
		t.Fatal(err)
	}
	got, err := reloaded.Load(ctx, "acct", "folder", providerKey)
	if err != nil {
		t.Fatal(err)
	}
	if got != state {
		t.Fatalf("reloaded=%+v want %+v", got, state)
	}
	if _, err := db.ExecContext(ctx, `UPDATE publication_intents SET lease_expires_at=now()-interval '1 second' WHERE id=$1`, intent.ID); err != nil {
		t.Fatal(err)
	}
	second, err := journal.Claim(ctx, intent.ID, nodeLeaseOf(t, db, "node"), "drive-state-worker-two", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	staleCtx := publicationfence.WithToken(ctx, fence)
	state.SessionURL = "https://upload.example.invalid/session/stale"
	if err := store.Save(staleCtx, "acct", "folder", providerKey, state); !errors.Is(err, ErrState) || !errors.Is(err, publicationintent.ErrLeaseLost) {
		t.Fatalf("stale fence save err=%v, want ErrState carrying publicationintent.ErrLeaseLost", err)
	}
	state.SessionURL = "https://upload.example.invalid/session/new"
	freshCtx := publicationfence.WithToken(ctx, second.Lease.FencingToken)
	if err := store.Save(freshCtx, "acct", "folder", providerKey, state); err != nil {
		t.Fatal(err)
	}
	got, err = reloaded.Load(ctx, "acct", "folder", providerKey)
	if err != nil || got != state {
		t.Fatalf("fresh persisted state=%+v err=%v", got, err)
	}
	wrong, _ := NewSQLStateStore(db, []byte("abcdef0123456789abcdef0123456789"))
	if _, err := wrong.Load(ctx, "acct", "folder", providerKey); err == nil {
		t.Fatal("wrong encryption key accepted")
	}
}

// The reverse lookup (file id -> logical destination) runs on every metadata
// lookup and exact-version read; migration 0014 must give it an index so it is
// not a sequential scan over the upload journal.
func TestSQLStateStoreDestinationForFileIsIndexed(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewSQLStateStore(db, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var indexdef string
	if err := db.QueryRowContext(ctx, `SELECT indexdef FROM pg_indexes WHERE schemaname=current_schema() AND tablename='publication_drive_uploads' AND indexname='publication_drive_uploads_account_file_idx'`).Scan(&indexdef); err != nil {
		t.Fatalf("reverse lookup index missing (migration 0014): %v", err)
	}
	if !strings.Contains(indexdef, "UNIQUE INDEX") || !strings.Contains(indexdef, "(account_id, drive_file_id)") {
		t.Fatalf("reverse lookup index must be unique on (account_id, drive_file_id): %s", indexdef)
	}
	if destination, err := store.DestinationForFile(ctx, "acct", "generated-id"); !errors.Is(err, ErrState) || destination != "" {
		t.Fatalf("unknown file id resolved to %q err=%v", destination, err)
	}
	if _, err := store.DestinationForFile(ctx, "", "generated-id"); !errors.Is(err, ErrState) {
		t.Fatalf("empty account err=%v", err)
	}
	// The same file id under a second destination/key is refused by the schema.
	if _, err := db.ExecContext(ctx, `INSERT INTO publication_drive_uploads(account_id,destination_id,idempotency_key,drive_file_id,drive_folder_id,drive_id) VALUES('acct','dest','key','generated-id','folder-id','')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO publication_drive_uploads(account_id,destination_id,idempotency_key,drive_file_id,drive_folder_id,drive_id) VALUES('acct','other','other-key','generated-id','folder-id','')`); err == nil {
		t.Fatal("duplicate file id accepted by the journal")
	}
}

// The journal row is bound to the intent it serves: fence, live lease, state
// publishing, provider account and logical destination must all agree with the
// write, and an existing row's physical binding (folder/drive/file) and first
// recorded revision are immutable. Ambiguous reverse lookups fail closed even
// if the unique index were dropped.
func TestSQLStateStoreSaveBindsRowToIntentAndPhysicalDestination(t *testing.T) {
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
	intent, err := journal.Create(ctx, publicationintent.Intent{ID: "bind-intent", IdempotencyKey: "client", OwnerID: 0, SourceNodeID: "node", SourcePath: "/staging/source", AssetID: "asset", AssetVersion: "version", DestinationID: "dest", TargetAccountID: "acct", ContentSize: 7, DigestAlgorithm: "sha256", ContentDigest: hex.EncodeToString(digest[:])})
	if err != nil {
		t.Fatal(err)
	}
	key := "publication-intent:" + intent.ID
	state := UploadState{FileID: "file-1", FolderID: "folder-1", DriveID: "drive-1", SessionURL: "https://upload.example.invalid/session/s"}

	// Staged (not publishing): the intent has not committed to a remote side effect.
	staged, err := journal.Claim(ctx, intent.ID, nodeLeaseOf(t, db, "node"), "bind-worker", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	stagedCtx := publicationfence.WithToken(ctx, staged.Lease.FencingToken)
	if err := store.Save(stagedCtx, "acct", "dest", key, state); !errors.Is(err, ErrState) {
		t.Fatalf("save while staged err=%v", err)
	}
	started, err := journal.StartPublishing(ctx, *staged.Lease)
	if err != nil {
		t.Fatal(err)
	}
	fenced := publicationfence.WithToken(ctx, started.FencingToken)

	for name, tc := range map[string]struct{ account, destination string }{
		"other account":     {"other-acct", "dest"},
		"other destination": {"acct", "other-dest"},
	} {
		if err := store.Save(fenced, tc.account, tc.destination, key, state); !errors.Is(err, ErrState) || errors.Is(err, publicationintent.ErrLeaseLost) {
			t.Fatalf("%s err=%v, want ErrState and not a lost lease", name, err)
		}
	}
	if err := store.Save(publicationfence.WithToken(ctx, started.FencingToken+7), "acct", "dest", key, state); !errors.Is(err, ErrState) || !errors.Is(err, publicationintent.ErrLeaseLost) {
		t.Fatalf("stale fence err=%v, want ErrState carrying publicationintent.ErrLeaseLost", err)
	}
	if err := store.Save(fenced, "acct", "dest", key, UploadState{FileID: "file-1"}); !errors.Is(err, ErrState) {
		t.Fatalf("unbound folder err=%v", err)
	}
	if err := store.Save(fenced, "acct", "dest", key, state); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(fenced, "acct", "dest", key, UploadState{FileID: "file-1", FolderID: "folder-2", DriveID: "drive-1", RevisionID: "r1"}); !errors.Is(err, ErrState) {
		t.Fatalf("folder rebinding err=%v", err)
	}
	if err := store.Save(fenced, "acct", "dest", key, UploadState{FileID: "file-1", FolderID: "folder-1", DriveID: "drive-2"}); !errors.Is(err, ErrState) {
		t.Fatalf("drive rebinding err=%v", err)
	}
	if err := store.Save(fenced, "acct", "dest", key, UploadState{FileID: "file-2", FolderID: "folder-1", DriveID: "drive-1"}); !errors.Is(err, ErrState) {
		t.Fatalf("file rebinding err=%v", err)
	}
	if err := store.Save(fenced, "acct", "dest", key, UploadState{FileID: "file-1", FolderID: "folder-1", DriveID: "drive-1", RevisionID: "r1"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(fenced, "acct", "dest", key, UploadState{FileID: "file-1", FolderID: "folder-1", DriveID: "drive-1", RevisionID: "r2"}); !errors.Is(err, ErrState) {
		t.Fatalf("revision replacement err=%v", err)
	}
	if err := store.Save(fenced, "acct", "dest", key, UploadState{FileID: "file-1", FolderID: "folder-1", DriveID: "drive-1"}); err != nil {
		t.Fatalf("revision-preserving update err=%v", err)
	}
	got, err := store.Load(ctx, "acct", "dest", key)
	if err != nil || got.RevisionID != "r1" || got.FolderID != "folder-1" || got.SessionURL == "" {
		t.Fatalf("loaded=%+v err=%v", got, err)
	}
	if destination, err := store.DestinationForFile(ctx, "acct", "file-1"); err != nil || destination != "dest" {
		t.Fatalf("reverse lookup dest=%q err=%v", destination, err)
	}
	// The current fence on an EXPIRED lease is a lost lease too.
	if _, err := db.ExecContext(ctx, `UPDATE publication_intents SET lease_expires_at=now()-interval '1 second' WHERE id=$1`, intent.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(fenced, "acct", "dest", key, state); !errors.Is(err, ErrState) || !errors.Is(err, publicationintent.ErrLeaseLost) {
		t.Fatalf("expired lease err=%v, want ErrState carrying publicationintent.ErrLeaseLost", err)
	}
	// Even without the unique index, an ambiguous reverse lookup fails closed.
	if _, err := db.ExecContext(ctx, `DROP INDEX publication_drive_uploads_account_file_idx`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO publication_drive_uploads(account_id,destination_id,idempotency_key,drive_file_id,drive_folder_id,drive_id) VALUES('acct','dest-2','key-2','file-1','folder-1','drive-1')`); err != nil {
		t.Fatal(err)
	}
	if destination, err := store.DestinationForFile(ctx, "acct", "file-1"); !errors.Is(err, ErrState) || destination != "" {
		t.Fatalf("ambiguous reverse lookup dest=%q err=%v", destination, err)
	}
}
