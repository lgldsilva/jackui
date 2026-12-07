package publicationintent

import (
	"context"
	"errors"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func refOf(in Intent) SourceRef {
	return SourceRef{NodeID: in.SourceNodeID, Path: in.SourcePath, AssetID: in.AssetID, AssetVersion: in.AssetVersion}
}

// The stager's tuple resolves to the origin journaled at Create, and only
// to it: every other field of the tuple must match too.
func TestOriginForSourceReturnsTheJournaledOrigin(t *testing.T) {
	store, err := NewPostgresStore(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in, err := store.Create(ctx, torrentFixture("origin-a"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.OriginForSource(ctx, refOf(in))
	if err != nil || got != *in.Origin {
		t.Fatalf("OriginForSource=%+v err=%v, want %+v", got, err, *in.Origin)
	}
	for name, mutate := range map[string]func(*SourceRef){
		"another node":    func(r *SourceRef) { r.NodeID = "node-other" },
		"another path":    func(r *SourceRef) { r.Path += ".other" },
		"another asset":   func(r *SourceRef) { r.AssetID += "-other" },
		"another version": func(r *SourceRef) { r.AssetVersion += "-other" },
	} {
		ref := refOf(in)
		mutate(&ref)
		if _, err := store.OriginForSource(ctx, ref); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: err=%v, want ErrNotFound", name, err)
		}
	}
}

// A manifest intent has no admitted origin: its tuple resolves to nothing.
func TestOriginForSourceIgnoresManifestIntents(t *testing.T) {
	store, err := NewPostgresStore(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	in, err := store.Create(context.Background(), stagedFixture())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.OriginForSource(context.Background(), refOf(in)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("manifest tuple err=%v, want ErrNotFound", err)
	}
}

// Two pieces intents naming the same tuple agree on one origin, or none is
// chosen. Since 0021 the database refuses the second origin at Create; rows
// written before it (simulated with the guard disabled) still fail closed.
func TestOriginForSourceRefusesAnAmbiguousTuple(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(context.Background(), `ALTER TABLE publication_intent_origins DISABLE TRIGGER trg_publication_intent_origin_binding`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	first := torrentFixture("origin-1")
	if _, err := store.Create(ctx, first); err != nil {
		t.Fatal(err)
	}
	same := torrentFixture("origin-2")
	same.AssetID, same.DestinationID = first.AssetID, "another-destination"
	if _, err := store.Create(ctx, same); err != nil {
		t.Fatal(err)
	}
	if got, err := store.OriginForSource(ctx, refOf(first)); err != nil || got != *first.Origin {
		t.Fatalf("two intents, one origin: %+v err=%v, want %+v", got, err, *first.Origin)
	}
	other := torrentFixture("origin-3")
	other.AssetID, other.DestinationID = first.AssetID, "third-destination"
	other.Origin.FileIndex++
	if _, err := store.Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	if _, err := store.OriginForSource(ctx, refOf(first)); !errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("two origins for one tuple err=%v, want ErrSourceMismatch", err)
	}
}

func TestOriginForSourceRefusesAnInvalidRef(t *testing.T) {
	store, err := NewPostgresStore(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	ok := refOf(torrentFixture("origin-x"))
	for name, mutate := range map[string]func(*SourceRef){
		"bad node":      func(r *SourceRef) { r.NodeID = "Node X" },
		"empty path":    func(r *SourceRef) { r.Path = "" },
		"empty asset":   func(r *SourceRef) { r.AssetID = "" },
		"empty version": func(r *SourceRef) { r.AssetVersion = "" },
	} {
		ref := ok
		mutate(&ref)
		if _, err := store.OriginForSource(context.Background(), ref); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: err=%v, want ErrInvalid", name, err)
		}
	}
	var nilStore *Store
	if _, err := nilStore.OriginForSource(context.Background(), ok); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil store err=%v, want ErrInvalid", err)
	}
}
