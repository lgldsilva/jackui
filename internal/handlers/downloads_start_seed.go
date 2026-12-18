package handlers

import (
	"net/http"
	"strconv"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

type localSeedClient interface {
	StartLocalSeed(metainfo.Hash, int, func() bool) bool
}

// DownloadsStartSeed reuses the same cached metadata and relocated storage as
// autoSeedCompleted. No client-provided path, magnet or target hash is opened.
func DownloadsStartSeed(store *downloads.Store, client localSeedClient) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil || id <= 0 {
			c.Status(http.StatusBadRequest)
			return
		}
		uid, _, _ := auth.UserIDFromCtx(c)
		ctx := c.Request.Context()
		d, err := store.Get(ctx, uid, id)
		if err != nil || d == nil {
			c.Status(http.StatusNotFound)
			return
		}
		var hash metainfo.Hash
		if d.Status != downloads.StatusCompleted || d.KeepSeeding || d.Archived() || hash.FromHexString(d.InfoHash) != nil {
			c.Status(http.StatusConflict)
			return
		}
		ok := client.StartLocalSeed(hash, d.FileIndex, func() bool {
			var saved bool
			saved, err = store.RequestLocalSeed(ctx, d)
			return err == nil && saved
		})
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		if !ok {
			c.Status(http.StatusConflict)
			return
		}

		c.Status(http.StatusNoContent)
	}
}
