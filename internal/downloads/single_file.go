package downloads

import "log"

// collapseSingleFile turns a watchlist's whole-torrent row into a file row once
// its torrent turns out to hold exactly one file. A watchlist asks for the whole
// torrent because it cannot know what is inside; with a single file the two
// mean the same, and only a file row is renamed, linked to a copy already on
// disk and found by later torrents. The other whole rows keep the shape their
// *arr or user asked for. When the index cannot be stored (the owner has a row
// for that file) the row stays whole, which downloads the same bytes.
func (w *Worker) collapseSingleFile(d *Download, t wholeTarget) {
	if d.Source != SourceWatchlist || !d.IsWholeTorrent() || len(t.Files()) != 1 {
		return
	}
	if err := w.store.SetFileIndex(w.writeCtx(), d.UserID, d.ID, 0); err != nil {
		log.Printf("downloads: #%d stays a whole-torrent row: %v", d.ID, err)
		return
	}
	d.FileIndex = 0
}
