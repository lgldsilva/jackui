package handlers

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

type publishedFileView struct {
	AssetID string `json:"assetId"`
	State   string `json:"state"`
}

// lookupPublishedFiles tells which files of some torrents the caller already
// publishes. It is a read; POST only because a show names many torrents.
func lookupPublishedFiles(c *gin.Context, packs PublicationPacks) {
	var req struct {
		InfoHashes []string `json:"infoHashes" binding:"required,dive,len=40,hexadecimal"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, errInvalidPublication)
		return
	}
	files, err := packs.FilesOf(c.Request.Context(), c.GetInt64(publicationUserKey), req.InfoHashes)
	if errors.Is(err, publicationintent.ErrInvalid) {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, errInvalidPublication)
		return
	}
	if err != nil {
		publicationInternal(c, err)
		return
	}
	out := make([]publishedFileView, 0, len(files))
	for _, f := range files {
		out = append(out, publishedFileView{AssetID: f.AssetID, State: string(f.State)})
	}
	c.JSON(http.StatusOK, out)
}
