package publicationdrive

import (
	"errors"
	"testing"

	"github.com/lgldsilva/jackui/internal/privateroots"
)

func TestPatchDestination(t *testing.T) {
	r, _ := newRegistry(t)
	ctx := t.Context()
	t.Cleanup(func() { privateroots.Default.Replace(nil) })
	if err := r.CreateDestination(ctx, Destination{AccountID: "a", LogicalID: "l", FolderID: "f", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	yes, no, path, bad, empty := true, false, "/mnt/privado/", "relative", ""
	want := func(enabled, perUser bool, seedPath string) {
		t.Helper()
		list, err := r.Destinations(ctx)
		if err != nil || len(list) != 1 || list[0].Enabled != enabled || list[0].PerUser != perUser || list[0].SeedPath != seedPath {
			t.Fatalf("destination = %+v (%v)", list, err)
		}
	}
	// Private needs the path: both only work together, in one write.
	if err := r.PatchDestination(ctx, "a", "l", DestinationPatch{SeedPath: &path, PerUser: &yes}); err != nil {
		t.Fatal(err)
	}
	want(true, true, "/mnt/privado")
	if !privateroots.Default.Is("/mnt/privado") {
		t.Error("the folder must close on this node at once")
	}
	if err := r.PatchDestination(ctx, "a", "l", DestinationPatch{Enabled: &no}); err != nil {
		t.Fatal(err)
	}
	want(false, true, "/mnt/privado")
	for name, tc := range map[string]struct {
		account, logical string
		patch            DestinationPatch
		err              error
	}{
		"nothing to change":    {"a", "l", DestinationPatch{}, ErrRegistryInvalid},
		"no account":           {"", "l", DestinationPatch{Enabled: &yes}, ErrRegistryInvalid},
		"relative path":        {"a", "l", DestinationPatch{SeedPath: &bad, Enabled: &yes}, ErrRegistryInvalid},
		"private without path": {"a", "l", DestinationPatch{SeedPath: &empty, Enabled: &yes}, ErrRegistryInvalid},
		"missing":              {"a", "x", DestinationPatch{PerUser: &no}, ErrRegistryNotFound},
	} {
		if err := r.PatchDestination(ctx, tc.account, tc.logical, tc.patch); !errors.Is(err, tc.err) {
			t.Errorf("%s: %v, want %v", name, err, tc.err)
		}
	}
	want(false, true, "/mnt/privado")
}
