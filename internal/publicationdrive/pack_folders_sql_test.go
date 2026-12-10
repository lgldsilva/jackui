package publicationdrive

import (
	"context"
	"errors"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/lgldsilva/jackui/internal/dbtest"
)

func TestSQLPackFolderJournal(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewSQLStateStore(db, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, ok, err := store.PackFolder(ctx, "acct", "dest", "root", "Pack"); ok || err != nil {
		t.Fatalf("empty journal: ok=%t err=%v", ok, err)
	}
	first, err := store.SavePackFolder(ctx, "acct", "dest", PackFolder{Path: "Pack", FolderID: "id-1", ParentID: "root", Root: "root"})
	if err != nil || first.FolderID != "id-1" {
		t.Fatalf("save = %+v %v", first, err)
	}
	// The first writer of a path wins; the loser gets the winner back.
	got, err := store.SavePackFolder(ctx, "acct", "dest", PackFolder{Path: "Pack", FolderID: "id-2", ParentID: "root", Root: "root"})
	if err != nil || got != first {
		t.Fatalf("second save = %+v %v, want %+v", got, err, first)
	}
	if f, ok, err := store.PackFolderByID(ctx, "acct", "dest", "id-1"); !ok || err != nil || f != first {
		t.Fatalf("by id = %+v %t %v", f, ok, err)
	}
	if _, ok, _ := store.PackFolderByID(ctx, "acct", "other-dest", "id-1"); ok {
		t.Fatal("a folder leaked across destinations")
	}
	// Folder ids are unique per account.
	if _, err := store.SavePackFolder(ctx, "acct", "dest", PackFolder{Path: "Other", FolderID: "id-1", ParentID: "root", Root: "root"}); err == nil {
		t.Fatal("duplicate folder id accepted")
	}
	// Another destination folder (a remapped logical destination) has its
	// own chain for the same path.
	if f, err := store.SavePackFolder(ctx, "acct", "dest", PackFolder{Path: "Pack", FolderID: "id-3", ParentID: "root-2", Root: "root-2"}); err != nil || f.FolderID != "id-3" {
		t.Fatalf("remapped root save = %+v %v", f, err)
	}
	// Replacement is a compare-and-set on the old folder id.
	next := PackFolder{Path: "Pack", FolderID: "id-4", ParentID: "root", Root: "root"}
	if f, err := store.ReplacePackFolder(ctx, "acct", "dest", PackFolder{Path: "Pack", FolderID: "stale", Root: "root"}, next); err != nil || f != first {
		t.Fatalf("stale CAS = %+v %v, want the journal unchanged", f, err)
	}
	if f, err := store.ReplacePackFolder(ctx, "acct", "dest", first, next); err != nil || f != next {
		t.Fatalf("CAS = %+v %v, want %+v", f, err, next)
	}
	if _, err := store.ReplacePackFolder(ctx, "acct", "dest", first, PackFolder{Path: "Other", FolderID: "id-5", ParentID: "root", Root: "root"}); !errors.Is(err, ErrState) {
		t.Fatalf("replacement of another path: %v", err)
	}
	first = next
	if _, err := db.ExecContext(ctx, `INSERT INTO publication_drive_uploads (account_id, destination_id, idempotency_key, drive_file_id, drive_folder_id)
	 VALUES ('acct', 'dest', 'key', 'file-1', 'id-4')`); err != nil {
		t.Fatal(err)
	}
	if folder, err := store.FileFolder(ctx, "acct", "file-1"); err != nil || folder != "id-4" {
		t.Fatalf("file folder = %q %v", folder, err)
	}
	if _, err := store.FileFolder(ctx, "acct", "unknown"); !errors.Is(err, ErrState) {
		t.Fatalf("unknown file: %v", err)
	}
	var nilStore *SQLStateStore
	if _, _, err := nilStore.PackFolder(ctx, "a", "d", "r", "p"); !errors.Is(err, ErrState) {
		t.Fatal("nil store PackFolder")
	}
	if _, _, err := store.PackFolderByID(ctx, "", "d", "p"); !errors.Is(err, ErrState) {
		t.Fatal("empty account PackFolderByID")
	}
	if _, err := store.SavePackFolder(ctx, "a", "d", PackFolder{Path: "p"}); !errors.Is(err, ErrState) {
		t.Fatal("incomplete folder saved")
	}
	if _, err := store.FileFolder(ctx, "a", ""); !errors.Is(err, ErrState) {
		t.Fatal("empty file id")
	}
	_ = db.Close()
	if _, _, err := store.PackFolder(ctx, "acct", "dest", "root", "Pack"); err == nil {
		t.Fatal("closed db PackFolder")
	}
	if _, err := store.SavePackFolder(ctx, "acct", "dest", PackFolder{Path: "x", FolderID: "y", ParentID: "z", Root: "r"}); err == nil {
		t.Fatal("closed db SavePackFolder")
	}
}
