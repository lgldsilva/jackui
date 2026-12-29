package downloads

import (
	"context"
	"slices"
	"testing"
)

func TestUnfinishedPaths(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	for i, set := range []string{
		"status = 'downloading', file_path = '/m/active.mkv'",
		"status = 'paused', file_path = '/m/paused.mkv', completion_dest = '/done/pack'",
		"status = 'failed', file_path = 'Pack/relative.mkv'",
		"status = 'completed', file_path = '/m/finished.mkv', completion_dest = '/done/finished'",
	} {
		d, err := s.Create(ctx, Download{UserID: 1, InfoHash: testHashHex, FileIndex: i, Name: "Pack", Magnet: "magnet:?xt=urn:btih:" + testHashHex})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE downloads SET `+set+` WHERE id = ?`, d.ID); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.UnfinishedPaths(ctx)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if want := []string{"/done/pack", "/m/active.mkv", "/m/paused.mkv"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.UnfinishedPaths(gone); err == nil {
		t.Fatal("a failed lookup must not read as nothing in progress")
	}
}
