package handlers

import (
	"errors"
	"mime/multipart"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/torrentcap"
)

// boundedTorrentUpload reads the multipart "file" field of a .torrent upload
// within torrentcap's bound. The routes using it are exempt from the global
// 2 MiB JSON cap (real .torrent files exceed it) but must not be unbounded —
// add-file is guest-reachable. The body may exceed the file cap by the
// multipart envelope (torrentcap.MultipartSlack); the file itself may not.
// A declared Content-Length over the body cap is refused upfront; a chunked
// body is cut by MaxBytesReader mid-read. On false the response is written.
func boundedTorrentUpload(c *gin.Context) (*multipart.FileHeader, bool) {
	if c.Request.ContentLength > torrentcap.MaxMultipartBytes {
		httpshared.RespondErrorMessage(c, http.StatusRequestEntityTooLarge, torrentcap.TooLargeMessage)
		return nil, false
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, torrentcap.MaxMultipartBytes)
	file, err := c.FormFile("file")
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) || strings.Contains(err.Error(), "request body too large") {
			httpshared.RespondErrorMessage(c, http.StatusRequestEntityTooLarge, torrentcap.TooLargeMessage)
			return nil, false
		}
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "file is required")
		return nil, false
	}
	if file.Size > torrentcap.MaxBytes {
		httpshared.RespondErrorMessage(c, http.StatusRequestEntityTooLarge, torrentcap.TooLargeMessage)
		return nil, false
	}
	return file, true
}

// acquireLargeTorrent holds a slot of torrentcap's large-parse gate for a
// document of size bytes (no-op below torrentcap.LargeThreshold), so a burst
// of big uploads can't parse/add many ~3x-in-memory documents at once. On
// false the response (503) is written.
func acquireLargeTorrent(c *gin.Context, size int64) (func(), bool) {
	release, err := torrentcap.AcquireLarge(c.Request.Context(), size)
	if err != nil {
		httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, err.Error())
		return nil, false
	}
	return release, true
}
