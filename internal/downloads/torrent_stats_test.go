package downloads

import (
	"testing"
	"time"
)

func TestAssignTorrentStats(t *testing.T) {
	day := func(n int) time.Time { return time.Date(2026, 1, n, 0, 0, 0, 0, time.UTC) }
	at := func(n int) *time.Time { d := day(n); return &d }
	list := []Download{
		{ID: 1, InfoHash: "done", Status: StatusCompleted, CreatedAt: day(3), CompletedAt: at(4)},
		{ID: 2, InfoHash: "done", Status: StatusCompleted, CreatedAt: day(2), CompletedAt: at(6)},
		{ID: 3, InfoHash: "part", Status: StatusDownloading, CreatedAt: day(1)},
		{ID: 4, InfoHash: "part", Status: StatusCompleted, CreatedAt: day(1), CompletedAt: at(2)},
		{ID: 5, InfoHash: "done", Status: StatusCompleted, CreatedAt: day(1), CompletedAt: at(9), ArchivedAt: at(9)},
		{ID: 6, Status: StatusQueued, CreatedAt: day(7)},
		{ID: 7, Status: StatusQueued, CreatedAt: day(8)},
	}
	AssignTorrentStats(list, func(int, string) TorrentStats { return TorrentStats{} })
	want := map[int][2]*time.Time{1: {at(2), at(6)}, 3: {at(1), nil}, 5: {at(1), at(9)}, 6: {at(7), nil}, 7: {at(8), nil}}
	for _, d := range list {
		w, first := want[d.ID]
		if !first {
			if d.TorrentStats != nil {
				t.Errorf("row %d: stats belong on the torrent's first row only", d.ID)
			}
			continue
		}
		if d.TorrentStats == nil || !d.TorrentStats.AddedAt.Equal(*w[0]) {
			t.Fatalf("row %d: stats = %+v, want added %v", d.ID, d.TorrentStats, w[0])
		}
		got := d.TorrentStats.CompletedAt
		if (got == nil) != (w[1] == nil) || (got != nil && !got.Equal(*w[1])) {
			t.Errorf("row %d: completed = %v, want %v", d.ID, got, w[1])
		}
	}
}
