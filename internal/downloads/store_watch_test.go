package downloads

import (
	"context"
	"errors"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/dbutil"
)

const watchHash = "0123456789abcdef0123456789abcdef01234567"

func newWatchStore(t *testing.T) *Store {
	t.Helper()
	pool := dbtest.NewDB(t)
	dbtest.SeedUsers(t, pool, 1, 2)
	s, err := New(pool)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func watchRow() Download {
	return Download{UserID: 1, InfoHash: watchHash, Name: "Pack", Magnet: "magnet:?xt=urn:btih:" + watchHash, DestBase: "/b", DestSubdir: "Movies"}
}

func TestEnqueueWatchedInsertsWholeTorrentRow(t *testing.T) {
	s := newWatchStore(t)
	ctx := context.Background()
	var seen int
	row, inserted, err := s.EnqueueWatched(ctx, watchRow(), WatchOptions{}, func(_ context.Context, tx *dbutil.Tx, d *Download) error {
		seen = d.ID
		return nil
	})
	if err != nil || !inserted || row == nil {
		t.Fatalf("enqueue: row=%v inserted=%v err=%v", row, inserted, err)
	}
	if seen != row.ID || row.FileIndex != FileIndexWholeTorrent || row.Status != StatusQueued || row.DestSubdir != "Movies" {
		t.Fatalf("unexpected row %+v (after saw %d)", row, seen)
	}
}

func TestEnqueueWatchedPausedStartsPaused(t *testing.T) {
	s := newWatchStore(t)
	row, inserted, err := s.EnqueueWatched(context.Background(), watchRow(), WatchOptions{Paused: true}, nil)
	if err != nil || !inserted || row.Status != StatusPaused {
		t.Fatalf("paused enqueue: %+v %v %v", row, inserted, err)
	}
}

func TestEnqueueWatchedExistingRowIsDuplicate(t *testing.T) {
	s := newWatchStore(t)
	ctx := context.Background()
	// A per-file row of the same torrent already exists (UI download of one file).
	first, err := s.Create(ctx, Download{UserID: 1, InfoHash: watchHash, FileIndex: 3, Name: "x", Magnet: "magnet:?xt=urn:btih:" + watchHash})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus(ctx, 1, first.ID, StatusPaused); err != nil {
		t.Fatal(err)
	}
	called := false
	row, inserted, err := s.EnqueueWatched(ctx, watchRow(), WatchOptions{}, func(context.Context, *dbutil.Tx, *Download) error { called = true; return nil })
	if err != nil || inserted || called || row == nil || row.ID != first.ID {
		t.Fatalf("duplicate: row=%+v inserted=%v called=%v err=%v", row, inserted, called, err)
	}
	got, _ := s.Get(ctx, 1, first.ID)
	if got.Status != StatusPaused {
		t.Fatalf("existing row must stay untouched, got %s", got.Status)
	}
}

func TestEnqueueWatchedArchivedRowIsDuplicate(t *testing.T) {
	s := newWatchStore(t)
	ctx := context.Background()
	row, _, err := s.EnqueueWatched(ctx, watchRow(), WatchOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE downloads SET archived_at=CURRENT_TIMESTAMP WHERE id=?`, row.ID); err != nil {
		t.Fatal(err)
	}
	again, inserted, err := s.EnqueueWatched(ctx, watchRow(), WatchOptions{}, nil)
	if err != nil || inserted || again.ID != row.ID {
		t.Fatalf("archived duplicate: %+v %v %v", again, inserted, err)
	}
}

func TestEnqueueWatchedOtherUserIsNotDuplicate(t *testing.T) {
	s := newWatchStore(t)
	ctx := context.Background()
	other := watchRow()
	other.UserID = 2
	if _, _, err := s.EnqueueWatched(ctx, other, WatchOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, inserted, err := s.EnqueueWatched(ctx, watchRow(), WatchOptions{}, nil); err != nil || !inserted {
		t.Fatalf("other user's row must not dedupe: %v %v", inserted, err)
	}
}

func TestEnqueueWatchedAfterErrorRollsBack(t *testing.T) {
	s := newWatchStore(t)
	ctx := context.Background()
	boom := errors.New("ledger down")
	if _, _, err := s.EnqueueWatched(ctx, watchRow(), WatchOptions{}, func(context.Context, *dbutil.Tx, *Download) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("want ledger error, got %v", err)
	}
	if _, err := s.GetByKey(ctx, 1, watchHash, FileIndexWholeTorrent); err == nil {
		t.Fatal("row must be rolled back when the ledger write fails")
	}
}

func TestEnqueueWatchedValidates(t *testing.T) {
	s := newWatchStore(t)
	bad := watchRow()
	bad.Magnet = ""
	if _, _, err := s.EnqueueWatched(context.Background(), bad, WatchOptions{}, nil); err == nil {
		t.Fatal("missing magnet must be refused")
	}
}

func TestIsUniqueViolation(t *testing.T) {
	if isUniqueViolation(errors.New("x")) || isUniqueViolation(nil) {
		t.Fatal("plain errors are not unique violations")
	}
	if !isUniqueViolation(codedErr("23505")) {
		t.Fatal("23505 is a unique violation")
	}
}

type codedErr string

func (c codedErr) Error() string    { return string(c) }
func (c codedErr) SQLState() string { return string(c) }
