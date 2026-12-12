package publicationdrive

import (
	"context"
	"errors"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func newRegistry(t *testing.T) (*Registry, func(string, string, string) int64) {
	t.Helper()
	db := dbtest.NewIsolatedDB(t)
	r, err := NewRegistry(db)
	if err != nil {
		t.Fatal(err)
	}
	return r, func(name, role, status string) int64 { return insertUser(t, db, name, role, status) }
}

func TestRegistryCreatesListsTogglesAndDeletesDestinations(t *testing.T) {
	r, _ := newRegistry(t)
	ctx := context.Background()
	d := Destination{AccountID: "acct@example.com", LogicalID: "library", FolderID: "folder-1", Enabled: true}
	if err := r.CreateDestination(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := r.CreateDestination(ctx, d); !errors.Is(err, ErrRegistryExists) {
		t.Fatalf("duplicate: err=%v, want ErrRegistryExists", err)
	}
	if err := r.CreateDestination(ctx, Destination{AccountID: "acct@example.com", LogicalID: "shared", FolderID: "folder-2", DriveID: "drive-9"}); err != nil {
		t.Fatal(err)
	}
	list, err := r.Destinations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].LogicalID != "library" || !list[0].Enabled || list[1].DriveID != "drive-9" || list[1].Enabled || list[0].CreatedAt.IsZero() {
		t.Fatalf("list=%+v", list)
	}
	if err := r.SetDestinationEnabled(ctx, "acct@example.com", "shared", true); err != nil {
		t.Fatal(err)
	}
	if err := r.SetDestinationEnabled(ctx, "acct@example.com", "missing", true); !errors.Is(err, ErrRegistryNotFound) {
		t.Fatalf("toggle missing: %v", err)
	}
	if err := r.DeleteDestination(ctx, "acct@example.com", "library"); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteDestination(ctx, "acct@example.com", "library"); !errors.Is(err, ErrRegistryNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
	if list, _ = r.Destinations(ctx); len(list) != 1 || !list[0].Enabled {
		t.Fatalf("after delete/toggle: %+v", list)
	}
}

func TestRegistryRefusesInvalidDestinations(t *testing.T) {
	r, _ := newRegistry(t)
	long := string(make([]byte, 300))
	for name, d := range map[string]Destination{
		"no account":     {LogicalID: "l", FolderID: "f"},
		"no logical":     {AccountID: "a", FolderID: "f"},
		"no folder":      {AccountID: "a", LogicalID: "l"},
		"root alias":     {AccountID: "a", LogicalID: "l", FolderID: "root"},
		"padded":         {AccountID: " a", LogicalID: "l", FolderID: "f"},
		"padded drive":   {AccountID: "a", LogicalID: "l", FolderID: "f", DriveID: "d "},
		"too long":       {AccountID: "a", LogicalID: long, FolderID: "f"},
		"control char":   {AccountID: "a", LogicalID: "l\n", FolderID: "f"},
		"slash in id":    {AccountID: "a", LogicalID: "l", FolderID: "f/../g"},
		"query in drive": {AccountID: "a", LogicalID: "l", FolderID: "f", DriveID: "d?x=1"},
		"invalid utf-8":  {AccountID: "a", LogicalID: "l\xff", FolderID: "f"},
	} {
		if err := r.CreateDestination(context.Background(), d); !errors.Is(err, ErrRegistryInvalid) {
			t.Fatalf("%s: err=%v, want ErrRegistryInvalid", name, err)
		}
	}
}

func TestRegistryGrantsAndRevokes(t *testing.T) {
	r, user := newRegistry(t)
	ctx := context.Background()
	if err := r.CreateDestination(ctx, Destination{AccountID: "acct", LogicalID: "library", FolderID: "f", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	alice := user("alice", "user", "active")
	if err := r.Grant(ctx, alice, "acct", "library"); err != nil {
		t.Fatal(err)
	}
	if err := r.Grant(ctx, alice, "acct", "library"); !errors.Is(err, ErrRegistryExists) {
		t.Fatalf("duplicate grant: %v", err)
	}
	for name, call := range map[string]func() error{
		"unknown destination": func() error { return r.Grant(ctx, alice, "acct", "missing") },
		"unknown user":        func() error { return r.Grant(ctx, 999_999, "acct", "library") },
	} {
		if err := call(); !errors.Is(err, ErrRegistryNotFound) {
			t.Fatalf("%s: err=%v, want ErrRegistryNotFound", name, err)
		}
	}
	for name, id := range map[string]int64{"anonymous user 0": 0, "negative": -1} {
		if err := r.Grant(ctx, id, "acct", "library"); !errors.Is(err, ErrRegistryInvalid) {
			t.Fatalf("%s: err=%v, want ErrRegistryInvalid", name, err)
		}
	}
	grants, err := r.Grants(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(grants) != 1 || grants[0].UserID != alice || grants[0].Username != "alice" || grants[0].AccountID != "acct" || grants[0].LogicalID != "library" || grants[0].CreatedAt.IsZero() {
		t.Fatalf("grants=%+v", grants)
	}
	if err := r.Revoke(ctx, alice, "acct", "library"); err != nil {
		t.Fatal(err)
	}
	if err := r.Revoke(ctx, alice, "acct", "library"); !errors.Is(err, ErrRegistryNotFound) {
		t.Fatalf("revoke twice: %v", err)
	}
}

// A user sees only the enabled destinations they hold a grant for, without
// the Drive folder they map to.
func TestRegistryListsTheDestinationsGrantedToAUser(t *testing.T) {
	r, user := newRegistry(t)
	ctx := context.Background()
	for _, d := range []Destination{
		{AccountID: "acct", LogicalID: "library", FolderID: "f1", Enabled: true},
		{AccountID: "acct", LogicalID: "archive", FolderID: "f2", Enabled: true},
		{AccountID: "acct", LogicalID: "off", FolderID: "f3", Enabled: false},
	} {
		if err := r.CreateDestination(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	alice, bob := user("alice", "user", "active"), user("bob", "user", "active")
	for _, l := range []string{"library", "off"} {
		if err := r.Grant(ctx, alice, "acct", l); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Grant(ctx, bob, "acct", "archive"); err != nil {
		t.Fatal(err)
	}
	got, err := r.GrantedTo(ctx, alice)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != (UserDestination{AccountID: "acct", LogicalID: "library"}) {
		t.Fatalf("alice=%+v, want only acct/library", got)
	}
	if got, err := r.GrantedTo(ctx, 0); err != nil || len(got) != 0 {
		t.Fatalf("user 0: %+v err=%v", got, err)
	}
}

func TestRegistryEncryptedDestination(t *testing.T) {
	r, _ := newRegistry(t)
	ctx := context.Background()
	for _, d := range []Destination{
		{AccountID: "acct@example.com", LogicalID: "open", FolderID: "folder-1", Enabled: true},
		{AccountID: "acct@example.com", LogicalID: "secret", FolderID: "folder-2", Enabled: true, Encrypted: true},
	} {
		if err := r.CreateDestination(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	list, err := r.Destinations(ctx)
	if err != nil || len(list) != 2 || list[0].Encrypted || !list[1].Encrypted {
		t.Fatalf("list=%+v err=%v", list, err)
	}
	guard := &SQLDestinationGuard{db: r.db}
	for logical, want := range map[string]bool{"open": false, "secret": true} {
		if got, err := guard.Encrypted(ctx, "acct@example.com", logical); err != nil || got != want {
			t.Fatalf("Encrypted(%s) = %v, %v; want %v", logical, got, err, want)
		}
	}
	if _, err := guard.Encrypted(ctx, "acct@example.com", "missing"); !errors.Is(err, ErrDestinationUnknown) {
		t.Fatalf("unknown destination: err=%v", err)
	}
}

// Regression: a pending upload session of an earlier destination with the
// same key would resume under the new flag and mix plain and encrypted
// bytes in one file, so an encrypted destination needs a fresh key.
func TestRegistryEncryptedDestinationRefusesKeyWithEarlierUploads(t *testing.T) {
	r, _ := newRegistry(t)
	ctx := context.Background()
	if _, err := r.db.ExecContext(ctx, `INSERT INTO publication_drive_uploads (account_id, destination_id, idempotency_key, drive_file_id, drive_folder_id)
	 VALUES ('acct@example.com', 'reused', 'k1', 'file-1', 'folder-1')`); err != nil {
		t.Fatal(err)
	}
	d := Destination{AccountID: "acct@example.com", LogicalID: "reused", FolderID: "folder-1", Encrypted: true}
	if err := r.CreateDestination(ctx, d); !errors.Is(err, ErrRegistryInUse) {
		t.Fatalf("err=%v, want ErrRegistryInUse", err)
	}
	d.Encrypted = false
	if err := r.CreateDestination(ctx, d); err != nil {
		t.Fatalf("a plain destination keeps the old behaviour: %v", err)
	}
}
