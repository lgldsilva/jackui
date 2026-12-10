package publicationintent

import (
	"context"
	"crypto/sha256"
	"encoding"
	"errors"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationpieces"
)

func sha256Checkpoint(t *testing.T, n int64) publicationpieces.Checkpoint {
	t.Helper()
	h := sha256.New()
	h.Write(make([]byte, n))
	state, err := h.(encoding.BinaryMarshaler).MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	return publicationpieces.Checkpoint{Offset: n, State: state}
}

// TestResumeCheckpointStoreKeepsTheMostRecentPerOrigin: Latest answers the
// greatest offset at or before the bound, per origin; Save prunes to the
// most recent ResumeCheckpointsKept; Forget drops only that origin's.
func TestResumeCheckpointStoreKeepsTheMostRecentPerOrigin(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewResumeCheckpointStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	origin := fixtureOrigin(10_000)
	other := origin
	other.FileIndex = 2
	for _, off := range []int64{100, 200, 300} {
		if err := store.Save(ctx, origin, sha256Checkpoint(t, off)); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Save(ctx, other, sha256Checkpoint(t, 50)); err != nil {
		t.Fatal(err)
	}
	// Idempotent re-save.
	if err := store.Save(ctx, origin, sha256Checkpoint(t, 200)); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		atMost, want int64
		ok           bool
	}{{99, 0, false}, {100, 100, true}, {250, 200, true}, {9_999, 300, true}} {
		cp, ok, err := store.Latest(ctx, origin, c.atMost)
		if err != nil || ok != c.ok || cp.Offset != c.want {
			t.Fatalf("Latest(%d) = %d,%v,%v want %d,%v", c.atMost, cp.Offset, ok, err, c.want, c.ok)
		}
		if ok && string(cp.State) != string(sha256Checkpoint(t, c.want).State) {
			t.Fatalf("Latest(%d) state differs", c.atMost)
		}
	}
	// A newer pass restarted from zero: its low checkpoints are the most
	// recent and survive the pruning; the oldest high ones go.
	for off := int64(1); off <= ResumeCheckpointsKept; off++ {
		if err := store.Save(ctx, origin, sha256Checkpoint(t, off*10)); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM publication_resume_checkpoints WHERE file_index=$1`, origin.FileIndex).Scan(&n); err != nil || n != ResumeCheckpointsKept {
		t.Fatalf("kept %d checkpoints (%v), want %d", n, err, ResumeCheckpointsKept)
	}
	if cp, ok, _ := store.Latest(ctx, origin, 9_999); !ok || cp.Offset != ResumeCheckpointsKept*10 {
		t.Fatalf("after pruning Latest = %d,%v", cp.Offset, ok)
	}
	if err := store.Forget(ctx, origin); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := store.Latest(ctx, origin, 9_999); ok {
		t.Fatal("checkpoint survived Forget")
	}
	if cp, ok, _ := store.Latest(ctx, other, 9_999); !ok || cp.Offset != 50 {
		t.Fatal("Forget dropped another origin's checkpoint")
	}
}

// TestResumeCheckpointStoreRefusesInvalidInput: nothing invalid reaches SQL,
// and the table's own checks refuse a state of the wrong size.
func TestResumeCheckpointStoreRefusesInvalidInput(t *testing.T) {
	if _, err := NewResumeCheckpointStore(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil db: %v", err)
	}
	var nilStore *ResumeCheckpointStore
	ctx := context.Background()
	origin := fixtureOrigin(1_000)
	good := sha256Checkpoint(t, 10)
	if err := nilStore.Save(ctx, origin, good); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil store Save: %v", err)
	}
	if _, _, err := nilStore.Latest(ctx, origin, 10); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil store Latest: %v", err)
	}
	if err := nilStore.Forget(ctx, origin); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil store Forget: %v", err)
	}
	db := dbtest.NewIsolatedDB(t)
	store, _ := NewResumeCheckpointStore(db)
	bad := origin
	bad.InfoHash = "nothex"
	for name, c := range map[string]struct {
		origin OriginIdentity
		cp     publicationpieces.Checkpoint
	}{
		"bad origin":  {bad, good},
		"zero offset": {origin, publicationpieces.Checkpoint{State: good.State}},
		"at the end":  {origin, publicationpieces.Checkpoint{Offset: 1_000, State: good.State}},
		"empty state": {origin, publicationpieces.Checkpoint{Offset: 10}},
	} {
		if err := store.Save(ctx, c.origin, c.cp); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: Save = %v", name, err)
		}
	}
	if _, _, err := store.Latest(ctx, bad, 10); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad origin Latest: %v", err)
	}
	if err := store.Forget(ctx, bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad origin Forget: %v", err)
	}
	if err := store.Save(ctx, origin, publicationpieces.Checkpoint{Offset: 10, State: []byte("short")}); err == nil {
		t.Fatal("the table accepted a state that is not 108 bytes")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := store.Save(cancelled, origin, good); err == nil {
		t.Fatal("Save on a cancelled context succeeded")
	}
	if _, _, err := store.Latest(cancelled, origin, 10); err == nil {
		t.Fatal("Latest on a cancelled context succeeded")
	}
}
