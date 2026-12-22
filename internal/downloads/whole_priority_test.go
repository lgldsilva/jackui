package downloads

import (
	"context"
	"testing"

	"github.com/anacrolix/torrent"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// A whole-torrent row is wanted through piece priorities only: the torrent-wide
// label must still reach its files, and stop doing so once it is archived.
func TestWholeTorrentRow_FollowsPriorityUntilArchived(t *testing.T) {
	s, err := streamer.NewOfflineForTesting(t.TempDir())
	if err != nil {
		t.Fatalf("NewOfflineForTesting: %v", err)
	}
	t.Cleanup(func() { s.Client().Close() })
	src := wholeSpecTorrent(t, "Pack", [][]string{{"a.bin"}, {"b.bin"}})
	mi := src.Metainfo()
	if _, err := s.AddMetainfo(context.Background(), &mi); err != nil {
		t.Fatalf("AddMetainfo: %v", err)
	}
	h := src.InfoHash()
	tor, ok := s.Client().Torrent(h)
	if !ok {
		t.Fatal("torrent not in the client")
	}
	w := &Worker{streamer: s}

	if _, whole, ok := w.initTarget(context.Background(), &Download{ID: 1, FileIndex: FileIndexWholeTorrent}, h, tor); !ok || whole == nil {
		t.Fatal("whole-torrent init failed")
	}
	if err := s.SetPriority(h, "high"); err != nil {
		t.Fatalf("SetPriority: %v", err)
	}
	for i := range tor.Files() {
		wantPrio(t, tor.Files(), i, torrent.PiecePriorityNow, "whole torrent wanted")
	}

	w.idleArchivedTorrent(h, nil)
	if err := s.SetPriority(h, "high"); err != nil {
		t.Fatalf("SetPriority after archive: %v", err)
	}
	for i := range tor.Files() {
		wantPrio(t, tor.Files(), i, torrent.PiecePriorityNone, "archived")
	}
}
