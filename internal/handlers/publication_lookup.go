package handlers

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

type publishedFileView struct {
	AssetID   string `json:"assetId"`
	State     string `json:"state"`
	AccountID string `json:"accountId"`
	LogicalID string `json:"logicalId"`
}

// lookupPublishedFiles tells which files of some torrents the caller already
// publishes, hidden ones left out as in downloads/lookup. Sending one of those
// again is caught when the publication is created.
func lookupPublishedFiles(c *gin.Context, packs PublicationPacks, curtain PublicationCurtain) {
	hashes, err := bindHashes(c)
	if err != nil {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, errInvalidPublication)
		return
	}
	visible, err := curtain.visibleIntents(c, "")
	if err != nil {
		publicationInternal(c, err)
		return
	}
	files, err := packs.FilesOf(c.Request.Context(), c.GetInt64(publicationUserKey), hashes, visible)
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
		out = append(out, publishedFileView{AssetID: f.AssetID, State: string(f.State), AccountID: f.AccountID, LogicalID: f.LogicalID})
	}
	c.JSON(http.StatusOK, out)
}
