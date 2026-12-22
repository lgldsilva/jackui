package downloads

import (
	"testing"
	"time"
)

func TestTorrentTimes(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	row := func(user, file int, hash string) *Download {
		t.Helper()
		d, err := s.Create(ctx, Download{UserID: user, InfoHash: hash, FileIndex: file, Name: "n", Magnet: "m", FileSize: 1})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	first, second := row(0, 0, "h"), row(0, 1, "h")
	added, completed, err := s.TorrentTimes(ctx, *second)
	if err != nil || !added.Equal(first.CreatedAt) || completed != nil {
		t.Fatalf("times = %v %v %v, want the first row's, not completed", added, completed, err)
	}
	for i, d := range []*Download{first, second} {
		if _, completed, err = s.TorrentTimes(ctx, *second); err != nil || completed != nil {
			t.Errorf("%d of 2 rows done: completed = %v (%v), want unknown", i, completed, err)
		}
		if err := s.SetStatus(ctx, 0, d.ID, StatusCompleted); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE downloads SET completed_at = now() WHERE id = ?`, d.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, completed, err = s.TorrentTimes(ctx, *second); err != nil || completed == nil {
		t.Errorf("every row done: completed = %v (%v)", completed, err)
	}
	gone := *first
	gone.InfoHash = "deleted"
	if added, _, err = s.TorrentTimes(ctx, gone); err != nil || !added.Equal(first.CreatedAt) {
		t.Errorf("no row left: added = %v (%v), want the row in hand", added, err)
	}
	now := time.Now()
	if _, completed, _ = s.TorrentTimes(ctx, Download{Status: StatusCompleted, CompletedAt: &now}); completed != &now {
		t.Error("a row without a hash stands alone")
	}
	_ = s.db.Close()
	if _, _, err = s.TorrentTimes(ctx, *first); err == nil {
		t.Error("closed pool: want an error")
	}
}

// Rows of one torrent whose hash is spelled differently count together.
func TestTorrentTimesOfMixedSpellings(t *testing.T) {
	s := newTestStore(t)
	upper, ids := mixedRows(t, s)
	setRows(t, s, "status='completed', completed_at=created_at, created_at=created_at - (3 - file_index) * interval '1 hour'")
	want, err := s.Get(t.Context(), 1, ids[0])
	if err != nil {
		t.Fatal(err)
	}
	setRows(t, s, "status='queued', completed_at=NULL WHERE file_index = 2")
	for _, hash := range []string{upper, testHashHex} {
		added, completed, err := s.TorrentTimes(t.Context(), Download{UserID: 1, InfoHash: hash})
		if err != nil || !added.Equal(want.CreatedAt) || completed != nil {
			t.Errorf("%s: %v, %v, %v; want %v and not completed", hash, added, completed, err, want.CreatedAt)
		}
	}
}
