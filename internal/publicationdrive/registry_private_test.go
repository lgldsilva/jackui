package publicationdrive

import (
	"context"
	"errors"
	"testing"

	"github.com/lgldsilva/jackui/internal/privateroots"
)

func TestRegistryPrivateDestination(t *testing.T) {
	r, user := newRegistry(t)
	ctx := context.Background()
	t.Cleanup(func() { privateroots.Default.Replace(nil) })
	rafa := user("Rafaella", "user", "active")
	if err := r.CreateDestination(ctx, Destination{AccountID: "a", LogicalID: "nopath", FolderID: "f0", PerUser: true}); !errors.Is(err, ErrRegistryInvalid) {
		t.Errorf("private without a seed path: %v", err)
	}
	for _, d := range []Destination{
		{AccountID: "a", LogicalID: "library", FolderID: "f1", SeedPath: "/mnt/gdrive"},
		{AccountID: "a", LogicalID: "privado", FolderID: "f2", SeedPath: "/mnt/gdrive/privado", Encrypted: true},
	} {
		if err := r.CreateDestination(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	if privateroots.Default.Holds("/mnt/gdrive/privado") {
		t.Fatal("nothing is private yet")
	}
	if err := r.SetDestinationPerUser(ctx, "a", "privado", true); err != nil {
		t.Fatal(err)
	}
	if !privateroots.Default.Is("/mnt/gdrive/privado") {
		t.Error("the folder must close on this node at once")
	}
	list, err := r.Destinations(ctx)
	if err != nil || len(list) != 2 || list[0].PerUser || !list[1].PerUser {
		t.Fatalf("destinations = %+v (%v)", list, err)
	}
	for _, tc := range []struct {
		user    int64
		logical string
		want    string
		err     error
	}{
		{rafa, "library", "", nil},
		{rafa, "privado", "Rafaella", nil},
		{rafa, "missing", "", ErrRegistryNotFound},
		{rafa + 100, "privado", "", ErrRegistryNotFound},
	} {
		if got, err := r.UserFolder(ctx, tc.user, "a", tc.logical); got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("UserFolder(%d, %s) = %q, %v; want %q, %v", tc.user, tc.logical, got, err, tc.want, tc.err)
		}
	}
	for name, err := range map[string]error{
		"a parent of another destination": r.SetDestinationPerUser(ctx, "a", "library", true),
		"a common one below":              r.CreateDestination(ctx, Destination{AccountID: "a", LogicalID: "sub", FolderID: "f3", SeedPath: "/mnt/gdrive/privado/x"}),
		"moving a common one inside":      r.SetDestinationSeedPath(ctx, "a", "library", "/mnt/gdrive/privado"),
	} {
		if !errors.Is(err, ErrRegistryPrivate) {
			t.Errorf("%s: %v, want ErrRegistryPrivate", name, err)
		}
	}
	if err := r.SetDestinationPerUser(ctx, "a", "missing", true); !errors.Is(err, ErrRegistryNotFound) {
		t.Errorf("missing: %v", err)
	}
	if err := r.SetDestinationPerUser(ctx, "", "x", true); !errors.Is(err, ErrRegistryInvalid) {
		t.Errorf("invalid key: %v", err)
	}
	if err := r.SetDestinationSeedPath(ctx, "a", "privado", ""); !errors.Is(err, ErrRegistryInvalid) {
		t.Errorf("clearing the path of a private destination: %v", err)
	}
}
