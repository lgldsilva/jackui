package publicationdrive

import (
	"context"
	"errors"
	"testing"
)

// A destination's seed_path (where its Drive folder is mounted on the
// primary) is set at creation or later, listed for the admin, and surfaces
// to a granted user only as "seedable".
func TestRegistrySeedPath(t *testing.T) {
	r, user := newRegistry(t)
	ctx := context.Background()
	mount, other := t.TempDir(), t.TempDir()
	if err := r.CreateDestination(ctx, Destination{AccountID: "acct", LogicalID: "library", FolderID: "f1", Enabled: true, SeedPath: mount}); err != nil {
		t.Fatal(err)
	}
	if err := r.CreateDestination(ctx, Destination{AccountID: "acct", LogicalID: "plain", FolderID: "f2", Enabled: true, Encrypted: true}); err != nil {
		t.Fatal(err)
	}
	list, err := r.Destinations(ctx)
	if err != nil || len(list) != 2 || list[0].SeedPath != mount || list[1].SeedPath != "" {
		t.Fatalf("list=%+v err=%v", list, err)
	}
	alice := user("alice", "user", "active")
	for _, l := range []string{"library", "plain"} {
		if err := r.Grant(ctx, alice, "acct", l); err != nil {
			t.Fatal(err)
		}
	}
	got, err := r.GrantedTo(ctx, alice)
	if err != nil || len(got) != 2 || !got[0].Seedable || got[1].Seedable || got[0].Encrypted || !got[1].Encrypted {
		t.Fatalf("granted=%+v err=%v, want library seedable and plain encrypted", got, err)
	}
	if err := r.SetDestinationSeedPath(ctx, "acct", "plain", other+"/"); err != nil {
		t.Fatal(err)
	}
	if err := r.SetDestinationSeedPath(ctx, "acct", "library", ""); err != nil {
		t.Fatal(err)
	}
	list, _ = r.Destinations(ctx)
	if list[0].SeedPath != "" || list[1].SeedPath != other {
		t.Fatalf("after set: %+v", list)
	}
	if err := r.SetDestinationSeedPath(ctx, "acct", "missing", other); !errors.Is(err, ErrRegistryNotFound) {
		t.Fatalf("missing destination: %v", err)
	}
	// Syntax only: the mount lives on the primary, the admin request may be
	// served by another node; the reconciler reports a missing mount.
	if err := r.SetDestinationSeedPath(ctx, "acct", "plain", "/mnt/not-mounted-here/jackui"); err != nil {
		t.Fatalf("a path missing on this node must be accepted: %v", err)
	}
	for _, bad := range []string{"relative", "/a/../b", "/a\x00b", "/" + string(make([]byte, 5000)), "/", "//"} {
		if err := r.SetDestinationSeedPath(ctx, "acct", "plain", bad); !errors.Is(err, ErrRegistryInvalid) {
			t.Fatalf("seed path %q: err=%v, want ErrRegistryInvalid", bad, err)
		}
	}
	if err := r.CreateDestination(ctx, Destination{AccountID: "acct", LogicalID: "bad", FolderID: "f3", SeedPath: "rel"}); !errors.Is(err, ErrRegistryInvalid) {
		t.Fatalf("create with a relative seed path: %v", err)
	}
}
