package handlers

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/torrentcap"
)

// PackTorrents records the .torrent a tracker issued again for a pack that
// seeds from Drive (streamer.SaveReplacement).
type PackTorrents interface {
	ReplacementStatus(old metainfo.Hash, owner int64) string
	SaveReplacement(old metainfo.Hash, owner int64, mi *metainfo.MetaInfo) (undone bool, err error)
}

// errReplaceElsewhere: seeding from Drive runs on the primary only, and so does
// the client that must open the new torrent.
const errReplaceElsewhere = "replace the .torrent on the main server: this node does not seed from Drive"

// registerPackTorrent mounts POST /publication/packs/:hash/torrent, multipart
// {file, accountId, logicalId}.
func registerPackTorrent(p *gin.RouterGroup, deps PublicationUserDeps) {
	p.POST("/packs/:hash/torrent", func(c *gin.Context) {
		if deps.PackTorrents == nil {
			httpshared.RespondErrorMessage(c, http.StatusConflict, errReplaceElsewhere)
			return
		}
		file, ok := boundedTorrentUpload(c)
		if !ok {
			return
		}
		key := publicationintent.PackKey{InfoHash: strings.ToLower(c.Param("hash")), AccountID: c.PostForm("accountId"), LogicalID: c.PostForm("logicalId")}
		var old metainfo.Hash
		if old.FromHexString(key.InfoHash) != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, errInvalidPack)
			return
		}
		if !ownsPack(c, deps, key) {
			return
		}
		src, err := file.Open()
		if err != nil {
			publicationInternal(c, err)
			return
		}
		defer func() { _ = src.Close() }()
		mi, err := torrentcap.Load(c.Request.Context(), src)
		if errors.Is(err, torrentcap.ErrBusy) {
			httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, err.Error())
			return
		}
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid .torrent file")
			return
		}
		undone, err := deps.PackTorrents.SaveReplacement(old, c.GetInt64(publicationUserKey), mi)
		if err != nil {
			respondReplacement(c, err)
			return
		}
		slog.InfoContext(c.Request.Context(), "publication: a pack's .torrent was replaced", "torrent", httpshared.SanitizeForLog(key.InfoHash[:8]), "undone", undone)
		c.JSON(http.StatusOK, gin.H{"undone": undone})
	})
}

// ownsPack: the caller publishes the pack and still holds the destination's
// grant. On false the response is written.
func ownsPack(c *gin.Context, deps PublicationUserDeps, key publicationintent.PackKey) bool {
	ctx, owner := c.Request.Context(), c.GetInt64(publicationUserKey)
	ok, err := granted(ctx, deps.Destinations, owner, key.AccountID, key.LogicalID)
	if err != nil {
		publicationInternal(c, err)
		return false
	}
	if !ok {
		httpshared.RespondErrorMessage(c, http.StatusForbidden, "not allowed to publish to this destination")
		return false
	}
	files, err := deps.Packs.PackPage(ctx, owner, key, publicationintent.PackAll, 0, 1, nil)
	if err != nil && !errors.Is(err, publicationintent.ErrInvalid) {
		publicationInternal(c, err)
		return false
	}
	if len(files) == 0 {
		httpshared.RespondErrorMessage(c, http.StatusNotFound, "pack not found")
		return false
	}
	return true
}

func respondReplacement(c *gin.Context, err error) {
	switch {
	case errors.Is(err, streamer.ErrReplacementMismatch), errors.Is(err, streamer.ErrReplacementTracker):
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, err.Error())
	case errors.Is(err, streamer.ErrReplacementNoOriginal), errors.Is(err, streamer.ErrReplacementActive):
		httpshared.RespondErrorMessage(c, http.StatusConflict, err.Error())
	default:
		publicationInternal(c, err)
	}
}
