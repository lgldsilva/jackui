package handlers

import (
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// enrichDisplayState fills displayState from in-memory data only: one O(1)
// streamer lookup per torrent and the last missing-files sweep, never a stat.
func enrichDisplayState(list []downloads.Download, store *downloads.Store, s *streamer.Streamer) {
	downloads.AssignDisplayStates(list, store.FileMissing, func(infoHash string) streamer.SwarmState {
		var h metainfo.Hash
		if h.FromHexString(infoHash) != nil {
			return streamer.SwarmState{}
		}
		return s.SwarmState(h)
	}, time.Now())
}
