package publicationnodes

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/nodelease"
	"github.com/lgldsilva/jackui/internal/publicationbridge"
	"github.com/lgldsilva/jackui/internal/publicationpieces"
)

func newStore(t *testing.T) (*Store, *sql.DB) {
	t.Helper()
	db := dbtest.NewIsolatedDB(t)
	s, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	return s, db
}

func lease(t *testing.T, db *sql.DB, node string) nodelease.Lease {
	t.Helper()
	nodes, err := nodelease.New(db)
	if err != nil {
		t.Fatal(err)
	}
	l, err := nodes.Acquire(context.Background(), node, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// Only nodes that announced direct publication and renewed recently are
// pickable; online is the live lease.
func TestListAndKnownOfferOnlyDirectCapableRecentNodes(t *testing.T) {
	s, db := newStore(t)
	ctx := context.Background()
	if got, err := s.List(ctx); err != nil || len(got) != 0 {
		t.Fatalf("empty List = %v, %v", got, err)
	}
	lease(t, db, "homelab")
	armLease := lease(t, db, "arm")
	lease(t, db, "nodirect")
	lease(t, db, "retired")
	lease(t, db, "silent") // never announced
	for node, direct := range map[string]bool{"homelab": true, "arm": true, "nodirect": false, "retired": true} {
		if err := s.Announce(ctx, node, direct); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Announce(ctx, "nodirect", false); err != nil { // re-announce upserts
		t.Fatal(err)
	}
	nodes, err := nodelease.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := nodes.Release(ctx, armLease); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE node_instances SET renewed_at = now() - interval '40 days' WHERE node_id = 'retired'`); err != nil {
		t.Fatal(err)
	}
	got, err := s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "arm" || got[0].Online || got[1].ID != "homelab" || !got[1].Online || got[1].LastSeen.IsZero() {
		t.Fatalf("List = %+v, want arm (offline) and homelab (online)", got)
	}
	for id, want := range map[string]bool{"arm": true, "homelab": true, "nodirect": false, "retired": false, "silent": false, "ghost": false, "Bad Id": false} {
		if ok, err := s.Known(ctx, id); err != nil || ok != want {
			t.Fatalf("Known(%q) = %v, %v; want %v", id, ok, err, want)
		}
	}
}

func TestSharedMetainfo(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	var h metainfo.Hash
	h[0] = 7
	if _, err := s.Metainfo(ctx, h); !errors.Is(err, publicationbridge.ErrNoMetainfo) {
		t.Fatalf("missing doc err=%v, want ErrNoMetainfo", err)
	}
	if err := s.PutMetainfo(ctx, h, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := s.PutMetainfo(ctx, h, []byte("second")); err != nil {
		t.Fatal(err)
	}
	if doc, err := s.Metainfo(ctx, h); err != nil || string(doc) != "first" {
		t.Fatalf("doc=%q err=%v, want the first write", doc, err)
	}
	for name, doc := range map[string][]byte{"empty": nil, "too big": bytes.Repeat([]byte("x"), int(publicationpieces.MaxMetainfoBytes)+1)} {
		if err := s.PutMetainfo(ctx, h, doc); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s doc err=%v, want ErrInvalid", name, err)
		}
	}
}

func TestStoreRefusesInvalidUse(t *testing.T) {
	if _, err := New(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("New(nil) err=%v", err)
	}
	var s *Store
	ctx := context.Background()
	var h metainfo.Hash
	if err := s.Announce(ctx, "arm", true); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := s.List(ctx); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := s.Known(ctx, "arm"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if err := s.PutMetainfo(ctx, h, []byte("x")); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := s.Metainfo(ctx, h); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	ok, _ := newStore(t)
	if err := ok.Announce(ctx, "Bad Id", true); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad node id err=%v", err)
	}
}

func TestStoreReportsQueryErrors(t *testing.T) {
	s, db := newStore(t)
	_ = db.Close()
	ctx := context.Background()
	var h metainfo.Hash
	if _, err := s.List(ctx); err == nil {
		t.Fatal("List on a closed pool succeeded")
	}
	if _, err := s.Known(ctx, "arm"); err == nil {
		t.Fatal("Known on a closed pool succeeded")
	}
	if err := s.Announce(ctx, "arm", true); err == nil {
		t.Fatal("Announce on a closed pool succeeded")
	}
	if _, err := s.Metainfo(ctx, h); err == nil || errors.Is(err, publicationbridge.ErrNoMetainfo) {
		t.Fatalf("Metainfo on a closed pool err=%v", err)
	}
}
