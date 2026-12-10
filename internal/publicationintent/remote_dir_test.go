package publicationintent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func TestValidRemoteDir(t *testing.T) {
	for dir, want := range map[string]bool{
		"":                         true,
		"Pack":                     true,
		"Pack/Season 1":            true,
		"Pack/.hidden/x":           true,
		"/Pack":                    false,
		"Pack/":                    false,
		"Pack//x":                  false,
		"Pack/..":                  false,
		"./x":                      false,
		"Pack/ padded":             false,
		"Pa\x00ck":                 false,
		"Pack/\u0085":              false,
		strings.Repeat("a/", 2049): false,
	} {
		if got := ValidRemoteDir(dir); got != want {
			t.Errorf("ValidRemoteDir(%q) = %t, want %t", dir, got, want)
		}
	}
}

func TestPlacementContext(t *testing.T) {
	ctx := context.Background()
	if WithRemoteDir(ctx, "") != ctx || RemoteDirFrom(ctx) != "" {
		t.Fatal("an empty dir must leave the context unchanged")
	}
	got := withPlacement(ctx, Intent{DisplayName: "e01.mkv", RemoteDir: "Pack/S1"})
	if DisplayNameFrom(got) != "e01.mkv" || RemoteDirFrom(got) != "Pack/S1" {
		t.Fatalf("placement = %q in %q", DisplayNameFrom(got), RemoteDirFrom(got))
	}
}

func TestPostgresRemoteDirRoundTrip(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := torrentFixture("pub-pack")
	in.DisplayName, in.RemoteDir = "e01.mkv", "Pack/Season 1"
	created, err := store.Create(ctx, in)
	if err != nil || created.RemoteDir != in.RemoteDir {
		t.Fatalf("Create dir=%q err=%v", created.RemoteDir, err)
	}
	if got, err := store.Get(ctx, in.ID); err != nil || got.RemoteDir != in.RemoteDir {
		t.Fatalf("Get dir=%q err=%v", got.RemoteDir, err)
	}
	bad := torrentFixture("pub-pack-bad")
	bad.RemoteDir = "Pack/../etc"
	if _, err := store.Create(ctx, bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("traversal dir: %v", err)
	}
	// The schema refuses it too, whatever writes the row.
	if _, err := db.ExecContext(ctx, `UPDATE publication_intents SET remote_dir = 'a//b' WHERE id = $1`, in.ID); err == nil {
		t.Fatal("the schema accepted an empty path component")
	}
}
