package handlers

import (
	"errors"
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// Fixed texts the recheck route answers with. The underlying errors name
// on-disk paths (anacrolix storage), the stored source (EnsureActive) or SQL
// (the store), so their detail goes to the server log only (#321).
const (
	errRecheckLoad     = "failed to load torrent"
	errRecheckFailed   = "recheck failed"
	errRecheckInternal = "recheck: internal error"
	errRecheckShutdown = "server shutting down"
)

// respondRecheckLoadError answers a failed re-attach before the recheck. A
// .torrent fetch failure keeps its established generic text.
func respondRecheckLoadError(c *gin.Context, id int, err error) {
	if httpshared.AbortIfClientGone(c, err) {
		return
	}
	log.Printf("downloads recheck #%d: load torrent: %q", id, err.Error())
	msg := errRecheckLoad
	if errors.Is(err, streamer.ErrTorrentFetch) {
		msg = streamer.ErrTorrentFetch.Error()
	}
	httpshared.RespondErrorMessage(c, http.StatusBadGateway, msg)
}

// respondRecheckError answers a failed RecheckFile/RecheckAllFiles.
func respondRecheckError(c *gin.Context, id int, err error) {
	if httpshared.AbortIfClientGone(c, err) {
		return
	}
	log.Printf("downloads recheck #%d: %q", id, err.Error())
	switch {
	case errors.Is(err, streamer.ErrTorrentNotActive):
		httpshared.RespondErrorMessage(c, http.StatusBadGateway, streamer.ErrTorrentNotActive.Error())
	case errors.Is(err, streamer.ErrVerifyLimiterClosed):
		httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, errRecheckShutdown)
	default:
		httpshared.RespondErrorMessage(c, http.StatusBadGateway, errRecheckFailed)
	}
}

// respondRecheckInternal answers a store failure while resetting the row.
func respondRecheckInternal(c *gin.Context, id int, op string, err error) {
	log.Printf("downloads recheck #%d: %s: %q", id, op, err.Error())
	httpshared.RespondErrorMessage(c, http.StatusInternalServerError, errRecheckInternal)
}
