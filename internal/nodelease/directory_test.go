package nodelease

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestListShowsOnlineAndReleasedNodes(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	if got, err := s.List(ctx); err != nil || len(got) != 0 {
		t.Fatalf("List on an empty table = %v, %v; want an empty list", got, err)
	}
	mustAcquire(t, s, "homelab", time.Minute)
	expire(t, s, mustAcquire(t, s, "arm", time.Minute))
	got, err := s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "arm" || got[0].Online || got[1].ID != "homelab" || !got[1].Online {
		t.Fatalf("List = %+v, want arm offline then homelab online", got)
	}
	if got[1].LastSeen.IsZero() {
		t.Fatal("LastSeen not set")
	}
}

func TestKnown(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	mustAcquire(t, s, "arm", time.Minute)
	for id, want := range map[string]bool{"arm": true, "homelab": false, "Bad Id": false, "": false} {
		got, err := s.Known(ctx, id)
		if err != nil || got != want {
			t.Fatalf("Known(%q) = %v, %v; want %v", id, got, err, want)
		}
	}
}

func TestDirectoryRefusesInvalidUse(t *testing.T) {
	var nilStore *Store
	//nolint:staticcheck // SA1012: a nil context is the refused input.
	if _, err := nilStore.List(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil store List err=%v", err)
	}
	if _, err := nilStore.Known(context.Background(), "arm"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil store Known err=%v", err)
	}
	s := &Store{db: nil}
	if _, err := s.List(context.Background()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no-db List err=%v", err)
	}
}

func TestDirectoryReportsQueryErrors(t *testing.T) {
	s, db := newStore(t)
	_ = db.Close()
	if _, err := s.List(context.Background()); err == nil {
		t.Fatal("List on a closed pool succeeded")
	}
	if _, err := s.Known(context.Background(), "arm"); err == nil {
		t.Fatal("Known on a closed pool succeeded")
	}
}
