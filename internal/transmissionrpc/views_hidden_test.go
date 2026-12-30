package transmissionrpc

import (
	"github.com/anacrolix/torrent/metainfo"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
	"testing"
)

func TestTorrentGetIgnoresClientOnlyHandle(t *testing.T) {
	s, err := streamer.NewOfflineForTesting(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	hash := metainfo.Hash{1}
	hidden, _ := s.Client().AddTorrentInfoHash(hash)
	h := &Handler{streamer: s}
	rows := []downloads.Download{{InfoHash: hash.HexString(), UserID: 2, Status: downloads.StatusPaused}}
	if got := h.activeTorrentObjects(rows)[hash.HexString()]; got != nil || hidden == nil {
		t.Fatal("paused row exposed a client-only handle")
	}
}
