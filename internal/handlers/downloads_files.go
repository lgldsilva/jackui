package handlers

import (
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// withFinishedFiles lists the files of a completed whole-torrent download whose
// torrent is not active (never re-opened, or archived): all of them are on
// disk, and without the list there would be nothing to pick one from.
func withFinishedFiles(info *streamer.TorrentInfo, s *streamer.Streamer, d *downloads.Download) *streamer.TorrentInfo {
	if d.Status != downloads.StatusCompleted || !d.IsWholeTorrent() || info != nil && len(info.Files) > 0 {
		return info
	}
	var hash metainfo.Hash
	if hash.FromHexString(d.InfoHash) != nil {
		return info
	}
	files := s.CachedFiles(hash)
	if len(files) == 0 {
		return info
	}
	if info == nil {
		info = &streamer.TorrentInfo{}
	}
	if info.Status == "" {
		info.Status = "inactive" // files, but no swarm to show
	}
	for i := range files {
		files[i].Downloaded, files[i].Progress = files[i].Size, 1
	}
	info.InfoHash, info.Name, info.Files = d.InfoHash, d.Name, files
	return info
}
