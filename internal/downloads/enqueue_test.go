package downloads

import (
	"context"
	"strconv"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func newEnqStore(t *testing.T) *Store {
	t.Helper()
	pool := dbtest.NewDB(t)
	dbtest.SeedUsers(t, pool, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	s, err := New(pool)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestEnqueueMagnet(t *testing.T) {
	s := newEnqStore(t)
	if _, err := s.EnqueueMagnet(context.Background(), 3, "ABCDEF1234", "Show.S01E02.1080p", "magnet:?xt=urn:btih:abcdef1234", "trk"); err != nil {
		t.Fatal(err)
	}
	list, err := s.List(context.Background(), 3)
	if err != nil || len(list) != 1 {
		t.Fatalf("List: %v %v", list, err)
	}
	d := list[0]
	if d.InfoHash != "abcdef1234" {
		t.Fatalf("hash must be lower-cased, got %q", d.InfoHash)
	}
	if d.FileIndex != FileIndexWholeTorrent {
		t.Fatalf("FileIndex must be -2 (whole torrent), got %d", d.FileIndex)
	}
	if d.Source != SourceWatchlist {
		t.Fatalf("source = %q", d.Source)
	}
	if d.Status != StatusQueued || d.Name != "Show.S01E02.1080p" || d.Tracker != "trk" {
		t.Fatalf("row mismatch: %+v", d)
	}
	// Idempotent: a second enqueue of the same hash adds nothing.
	if _, err := s.EnqueueMagnet(context.Background(), 3, "abcdef1234", "Show.S01E02.1080p", "magnet:?xt=urn:btih:abcdef1234", "trk"); err != nil {
		t.Fatal(err)
	}
	list, _ = s.List(context.Background(), 3)
	if len(list) != 1 {
		t.Fatalf("enqueue must be idempotent, got %d rows", len(list))
	}
}

func TestEnqueueMagnet_RequiresHashAndMagnet(t *testing.T) {
	s := newEnqStore(t)
	if _, err := s.EnqueueMagnet(context.Background(), 1, "", "name", "magnet:x", ""); err == nil {
		t.Fatal("expected error without infoHash")
	}
	if _, err := s.EnqueueMagnet(context.Background(), 1, "hash", "name", "", ""); err == nil {
		t.Fatal("expected error without magnet")
	}
}

// Automation must neither resume what its owner paused nor add a second,
// overlapping selection of a torrent they already have: a best-file row left by
// an older release, a hand-picked file or an archived download.
func TestEnqueueMagnetLeavesTheOwnersRowsAlone(t *testing.T) {
	for _, idx := range []int{FileIndexAuto, 4, FileIndexWholeTorrent} {
		t.Run(strconv.Itoa(idx), func(t *testing.T) {
			s, ctx := newEnqStore(t), context.Background()
			row, err := s.Create(ctx, Download{UserID: 3, InfoHash: "abcdef1234", FileIndex: idx, Magnet: "magnet:x", Tracker: "mine"})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.SetStatus(ctx, 3, row.ID, StatusPaused); err != nil {
				t.Fatal(err)
			}
			for _, uid := range []int{3, 4} {
				added, err := s.EnqueueMagnet(ctx, uid, "ABCDEF1234", "Show", "magnet:y", "trk")
				if err != nil || added != (uid == 4) {
					t.Fatalf("account %d: added = %t, %v", uid, added, err)
				}
			}
			list, err := s.List(ctx, 3)
			if err != nil || len(list) != 1 || list[0].Status != StatusPaused || list[0].Tracker != "mine" {
				t.Errorf("the owner's rows after the hit = %+v, %v", list, err)
			}
			if other, _ := s.List(ctx, 4); len(other) != 1 {
				t.Errorf("another account's hit made %d rows, want 1", len(other))
			}
		})
	}
}
