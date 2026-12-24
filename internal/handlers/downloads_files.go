package handlers

import (
	"slices"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// wholeFiles is files as a completed whole-torrent row has them: all on disk.
// The live torrent counts the ones kept out of its seed as missing.
func wholeFiles(d *downloads.Download, files []streamer.FileInfo) []streamer.FileInfo {
	if d.Status != downloads.StatusCompleted || !d.IsWholeTorrent() {
		return files
	}
	files = slices.Clone(files)
	for i := range files {
		files[i].Downloaded, files[i].Progress = files[i].Size, 1
	}
	return files
}

// withFinishedFiles lists the files of a completed whole-torrent download, also
// when its torrent is not active (never re-opened, or archived): without the
// list there would be nothing to pick one from.
func withFinishedFiles(info *streamer.TorrentInfo, s *streamer.Streamer, d *downloads.Download) *streamer.TorrentInfo {
	if d.Status != downloads.StatusCompleted || !d.IsWholeTorrent() {
		return info
	}
	if info != nil && len(info.Files) > 0 {
		live := *info
		live.Files = wholeFiles(d, info.Files)
		return &live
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
	info.InfoHash, info.Name, info.Files = d.InfoHash, d.Name, wholeFiles(d, files)
	return info
}
