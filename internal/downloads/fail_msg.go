package downloads

import (
	"errors"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// loadTorrentFailure is the text a failed init stores on the row (shown to its
// owner) and pushes to ntfy. A .torrent fetch failure reads as the generic
// message: its detail names the indexer host and the address it resolved to,
// which belongs in the server log, not in the UI. Other failures (bad magnet,
// metadata timeout) keep their detail.
func loadTorrentFailure(err error) string {
	if errors.Is(err, errDestinationDenied) {
		return errDestinationDenied.Error() // not a torrent problem
	}
	if errors.Is(err, streamer.ErrTorrentFetch) {
		return "load torrent: " + streamer.ErrTorrentFetch.Error()
	}
	return "load torrent: " + err.Error()
}
