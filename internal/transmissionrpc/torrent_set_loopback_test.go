package transmissionrpc

import (
	"errors"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

func TestTrackerSetRefusesLoopbackUploadTotal(t *testing.T) {
	s, err := streamer.NewOfflineForTesting(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	piece := metainfo.HashBytes([]byte("x"))
	raw, err := bencode.Marshal(metainfo.Info{Name: "public", PieceLength: packPiece, Length: 1, Pieces: piece[:]})
	if err != nil {
		t.Fatal(err)
	}
	info, err := s.AddMetainfo(t.Context(), &metainfo.MetaInfo{InfoBytes: raw})
	if err != nil {
		t.Fatal(err)
	}
	release, err := s.ServeLoopback(metainfo.HashBytes(raw), 0)
	if err != nil {
		t.Fatal(err)
	}
	release()
	h := &Handler{streamer: s}
	d := downloads.Download{InfoHash: info.InfoHash}
	const protected = "https://tracker.amigos-share.club/announce"
	for key, arg := range map[string]any{"trackerList": protected, "trackerAdd": []any{protected}, "trackerReplace": []any{[]any{1, protected}}} {
		if err := h.applyAllTorrentSetArgs(d, map[string]any{key: arg}); !errors.Is(err, streamer.ErrLoopbackServed) {
			t.Errorf("%s should report rejection, got %v", key, err)
		}
	}
	if s.ProtectedTorrent(metainfo.HashBytes(raw)) {
		t.Fatal("attached a protected tracker")
	}
	if err := h.applyAllTorrentSetArgs(d, map[string]any{"trackerList": announce}); err != nil {
		t.Fatal(err)
	}
}
