package handlers

import (
	"errors"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/torrentcap"
)

// bindImportRequest reads POST /api/stream/import. The route is exempt from
// the global JSON cap so a .torrent can come as a multipart "file" (bounded by
// torrentcap, like add-file) — base64 inside JSON would inflate it by a third
// and parse it twice. A JSON body (magnet, or a small torrentB64) keeps the
// global JSON cap, applied here instead of by the middleware. On false the
// response is written.
func bindImportRequest(c *gin.Context) (importReq, []byte, bool) {
	if mt, _, err := mime.ParseMediaType(c.GetHeader("Content-Type")); err == nil && mt == "multipart/form-data" {
		return bindImportMultipart(c)
	}
	var req importReq
	if c.Request.ContentLength > middleware.DefaultJSONBodyCap {
		httpshared.RespondErrorMessage(c, http.StatusRequestEntityTooLarge, "request body too large")
		return req, nil, false
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, middleware.DefaultJSONBodyCap)
	if err := c.ShouldBindJSON(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			httpshared.RespondErrorMessage(c, http.StatusRequestEntityTooLarge, "request body too large")
			return req, nil, false
		}
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid body")
		return req, nil, false
	}
	return req, nil, true
}

// bindImportMultipart reads a multipart import: it carries a .torrent "file"
// (required) plus optional "name"/"folderId". A magnet import stays JSON.
func bindImportMultipart(c *gin.Context) (importReq, []byte, bool) {
	var req importReq
	file, ok := boundedTorrentUpload(c)
	if !ok {
		return req, nil, false
	}
	src, err := file.Open()
	if err != nil {
		httpshared.RespondError(c, http.StatusInternalServerError, err)
		return req, nil, false
	}
	defer func() { _ = src.Close() }()
	data, err := torrentcap.ReadAll(src)
	if err != nil {
		if errors.Is(err, torrentcap.ErrTooLarge) {
			httpshared.RespondErrorMessage(c, http.StatusRequestEntityTooLarge, torrentcap.TooLargeMessage)
		} else {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "failed to read .torrent")
		}
		return req, nil, false
	}
	req.Name = c.PostForm("name")
	if raw := strings.TrimSpace(c.PostForm("folderId")); raw != "" {
		id, err := strconv.Atoi(raw)
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid folderId")
			return req, nil, false
		}
		req.FolderID = &id
	}
	return req, data, true
}
