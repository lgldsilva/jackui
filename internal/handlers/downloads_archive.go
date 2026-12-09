package handlers

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

// downloadsArchiveBatchMax caps IDs per POST /downloads/batch/archive.
const downloadsArchiveBatchMax = 500

// DownloadArchiver is the slice of the downloads worker the archive handlers
// need: stop every torrent activity of a just-archived row (keeping the row
// and its files) and resume a just-unarchived one. nil is valid (no worker
// running): the store change alone already keeps the tick and the boot
// seeding away from an archived row.
type DownloadArchiver interface {
	Archive(d downloads.Download)
	Unarchive(d downloads.Download)
}

// DownloadsArchive handles PUT (archived=true) and DELETE (archived=false)
// /api/downloads/:id/archive. Archive = stop the seed/download and keep the
// item to resume later; unarchive = resume it. Idempotent; 404 when the row is
// not the caller's (an admin may act on any row, like DownloadsDelete); 409
// (code seeds_publication) for the row a Drive publication seeds through,
// whose archive state follows the publication.
func DownloadsArchive(store *downloads.Store, worker DownloadArchiver, archived bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrInvalidID)
			return
		}
		wctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		userID, isAdmin, _ := auth.UserIDFromCtx(c)
		row, err := archiveOne(wctx, store, worker, userID, isAdmin, id, archived)
		if errors.Is(err, downloads.ErrSeedsPublication) {
			// The Drive publication owns this row's archive state.
			c.JSON(http.StatusConflict, gin.H{"error": "archive the Drive publication instead", "code": "seeds_publication"})
			return
		}
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		if row == nil {
			httpshared.RespondErrorMessage(c, http.StatusNotFound, errDownloadNotFound)
			return
		}
		log.Printf("downloads: archive=%v user=%d id=%d admin=%v", archived, userID, row.ID, isAdmin)
		c.JSON(http.StatusOK, row)
	}
}

// DownloadsBatchArchive handles POST /api/downloads/batch/archive
// {ids:[...], archived:bool} → {affected,total,failed}. Same scoping and
// semantics as the singular route; IDs that are missing, not the caller's or
// a publication's seed row land in failed.
func DownloadsBatchArchive(store *downloads.Store, worker DownloadArchiver) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			IDs      []int `json:"ids"`
			Archived *bool `json:"archived"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 || req.Archived == nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "ids and archived are required")
			return
		}
		if len(req.IDs) > downloadsArchiveBatchMax {
			httpshared.RespondErrorMessage(c, http.StatusRequestEntityTooLarge, "too many ids")
			return
		}
		userID, isAdmin, _ := auth.UserIDFromCtx(c)
		affected, failed := 0, make([]int, 0)
		for _, id := range req.IDs {
			ictx, icancel := itemCtx(c.Request.Context())
			row, err := archiveOne(ictx, store, worker, userID, isAdmin, id, *req.Archived)
			icancel()
			if err != nil || row == nil {
				failed = append(failed, id)
				continue
			}
			affected++
		}
		op := "batchUnarchive"
		if *req.Archived {
			op = "batchArchive"
		}
		log.Printf("downloads: %s user=%d total=%d affected=%d failed=%v admin=%v",
			op, userID, len(req.IDs), affected, httpshared.SanitizeIntSlice(failed), isAdmin)
		c.JSON(http.StatusOK, gin.H{"affected": affected, "total": len(req.IDs), "failed": failed})
	}
}

// archiveOne flips one row and tells the worker; nil row = not found.
func archiveOne(ctx context.Context, store *downloads.Store, worker DownloadArchiver, userID int, isAdmin bool, id int, archived bool) (*downloads.Download, error) {
	row, err := store.SetArchivedScoped(ctx, userID, id, isAdmin, archived)
	if err != nil || row == nil || worker == nil {
		return row, err
	}
	if archived {
		worker.Archive(*row)
	} else {
		worker.Unarchive(*row)
	}
	return row, nil
}
