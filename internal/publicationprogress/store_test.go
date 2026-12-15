package publicationprogress

import (
	"context"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := New(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Each node owns its rows: Replace writes its running uploads and removes
// its finished ones, never another node's; Fresh lists them all.
func TestReplaceIsPerNode(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.Replace(ctx, "arm", []Snapshot{{IntentID: "a", Bytes: 10, RateBps: 5}, {IntentID: "b", Bytes: 20}}))
	must(s.Replace(ctx, "home", []Snapshot{{IntentID: "c", Bytes: 30, RateBps: 7}}))
	must(s.Replace(ctx, "arm", []Snapshot{{IntentID: "a", Bytes: 15, RateBps: 6}}))

	got, err := s.Fresh(ctx)
	must(err)
	if len(got) != 2 {
		t.Fatalf("Fresh = %+v", got)
	}
	if a := got["a"]; a.NodeID != "arm" || a.Bytes != 15 || a.RateBps != 6 {
		t.Fatalf("a = %+v", a)
	}
	if c := got["c"]; c.NodeID != "home" || c.Bytes != 30 {
		t.Fatalf("c = %+v", c)
	}
	must(s.Replace(ctx, "arm", nil))
	got, err = s.Fresh(ctx)
	must(err)
	if _, ok := got["a"]; ok || len(got) != 1 {
		t.Fatalf("after an empty Replace the node's rows must be gone: %+v", got)
	}
}

func TestStaleRowsAreIgnored(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	if err := s.Replace(ctx, "arm", []Snapshot{{IntentID: "old", Bytes: 1}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE publication_progress SET updated_at = now() - interval '5 minutes'`); err != nil {
		t.Fatal(err)
	}
	got, err := s.Fresh(ctx)
	if err != nil || len(got) != 0 {
		t.Fatalf("a stale row must not count: %+v err=%v", got, err)
	}
}

func TestInvalidArguments(t *testing.T) {
	var nilStore *Store
	if err := nilStore.Replace(context.Background(), "arm", nil); err != ErrInvalid {
		t.Fatalf("nil store: %v", err)
	}
	if _, err := nilStore.Fresh(context.Background()); err != ErrInvalid {
		t.Fatalf("nil store Fresh: %v", err)
	}
	if _, err := New(nil); err != ErrInvalid {
		t.Fatalf("New(nil): %v", err)
	}
	s := newStore(t)
	if err := s.Replace(context.Background(), "", nil); err != ErrInvalid {
		t.Fatalf("empty node: %v", err)
	}
	// Ids out of bounds are skipped, not written.
	long := make([]byte, maxIntentID+1)
	for i := range long {
		long[i] = 'x'
	}
	if err := s.Replace(context.Background(), "arm", []Snapshot{{IntentID: ""}, {IntentID: string(long)}, {IntentID: "ok", Bytes: -3}}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Fresh(context.Background())
	if len(got) != 1 || got["ok"].Bytes != 0 {
		t.Fatalf("got %+v", got)
	}
}
