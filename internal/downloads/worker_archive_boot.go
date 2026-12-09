package downloads

// bootArchived prepares an archived row at boot: its data is retained (never
// registered — that would keep its torrent alive) and an interrupted move is
// flipped back to `downloading` like any other, so unarchiving re-runs it.
func bootArchived(cfg WorkerConfig, d Download) {
	if d.Status == StatusMoving {
		rescueInterruptedMove(cfg, d)
		return
	}
	if archivedRetention(d, cfg.DownloadDir) {
		cfg.Streamer.RetainFiles(d.Name)
	}
}

// protectForMove keeps a re-dispatched move's cache source from the GC: a
// registration for a live row, a retention for an archived one (whose torrent
// must not be kept alive).
func protectForMove(cfg WorkerConfig, d Download) {
	if d.Archived() {
		cfg.Streamer.RetainFiles(d.Name)
		return
	}
	cfg.Streamer.RegisterDownload(d.Name)
}
