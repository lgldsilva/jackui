package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// lookupBodyCap holds the most hashes a lookup takes (43 bytes each).
const lookupBodyCap = 64 << 10

type hashLookup struct {
	InfoHashes []string `json:"infoHashes" binding:"required,min=1,max=1000,dive,len=40,hexadecimal"`
}

// bindHashes reads a lookup's torrents; a read, POST only because they are many.
func bindHashes(c *gin.Context) ([]string, error) {
	var req hashLookup
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, lookupBodyCap)
	err := c.ShouldBindJSON(&req)
	return req.InfoHashes, err
}

type ownedFileView struct {
	InfoHash  string `json:"infoHash"`
	FileIndex int    `json:"fileIndex"`
}

// DownloadsLookup handles POST /api/downloads/lookup {infoHashes}: the files of
// these torrents the caller has in the queue or finished, archived included.
func DownloadsLookup(store *downloads.Store, s *streamer.Streamer, browser *local.Browser, authStore *auth.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		hashes, err := bindHashes(c)
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "infoHashes must be 1 to 1000 torrent hashes")
			return
		}
		userID, _, _ := auth.UserIDFromCtx(c)
		list, err := store.ForTorrents(c.Request.Context(), userID, hashes)
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		hidden, err := buildHiddenDownloadFilter(c, s, browser, authStore, userID, false)
		if abortIfNoCurtain(c, err) {
			return
		}
		list = dropHiddenDownloads(list, hidden)
		out := make([]ownedFileView, 0, len(list))
		for _, d := range list {
			out = append(out, ownedFileView{InfoHash: d.InfoHash, FileIndex: d.FileIndex})
		}
		c.JSON(http.StatusOK, out)
	}
}
