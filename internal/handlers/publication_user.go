package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/publicationdrive"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationrequest"
)

// PublicationUserDeps are what the user-facing publication routes need.
type PublicationUserDeps struct {
	Publisher interface {
		PublishDownload(ctx context.Context, userID int64, downloadID int, account, logical string) (publicationintent.Intent, error)
		PublishDirect(ctx context.Context, userID int64, r publicationrequest.DirectRequest) (publicationintent.Intent, error)
	}
	Intents interface {
		ForOwner(ctx context.Context, owner int64, limit int, only []string) ([]publicationintent.Intent, error)
		Cancel(ctx context.Context, owner int64, id string) (publicationintent.Intent, error)
	}
	// Progress reports the bytes this node has read for a source being
	// published (nil: no progress is reported).
	PrimaryProgress PublicationProgress
	Progress        PublicationProgress
	Destinations    interface {
		GrantedTo(ctx context.Context, userID int64) ([]publicationdrive.UserDestination, error)
	}
	// Seeds turns seeding from Drive on and off (nil: the seed routes are
	// not mounted and POST /direct ignores "seed").
	Seeds PublicationSeeds
	// Archive archives/unarchives a publication (nil: the routes are not
	// mounted).
	Archive PublicationArchive
	// Nodes lists the nodes a direct publication may be sent to (nil: the
	// nodes route is not mounted and the UI offers no node choice).
	Nodes PublicationNodes
	// Packs lists and controls the caller's packs (nil: the pack routes are
	// not mounted and GET /intents ignores ?standalone).
	Packs PublicationPacks
	// PackTorrents replaces the .torrent of a pack that seeds from Drive (nil,
	// off the primary: the route says where to do it).
	PackTorrents PackTorrents
	// Throttles shows Drive throttles on the pack cards (nil: none shown).
	Throttles PublicationThrottles
	// Batches runs batch requests in the background (nil Runner: the batch
	// routes are not mounted).
	Batches PublicationBatches
	// Files hands published files back to their owner (nil: the file and
	// google routes are not mounted).
	Files *PublicationFiles
	// Curtain keeps what the caller hid out of the listings.
	Curtain PublicationCurtain
	// NodeID is this node: the one "automatic" runs a direct publication on.
	NodeID string
	// UserOf returns the authenticated caller (auth.UserIDFromCtx).
	UserOf func(*gin.Context) (int64, bool)
}

// errInvalidPublication answers a malformed publication request.
const errInvalidPublication = "invalid publication request"

// PublicationProgress is the node's live read counter per intent.
type PublicationProgress interface {
	BytesRead(intentID string) (int64, bool)
}

// PublicationRates is optionally implemented by a PublicationProgress that
// also knows each running upload's speed (bytes per second).
type PublicationRates interface {
	RateBps(intentID string) (int64, bool)
}

// rateOf is intentID's upload speed when progress knows it.
func rateOf(progress PublicationProgress, intentID string) (int64, bool) {
	if r, ok := progress.(PublicationRates); ok {
		return r.RateBps(intentID)
	}
	return 0, false
}

// RegisterPublicationUser mounts the routes a signed-in user publishes
// with; everything is scoped to the caller, and the anonymous user 0 gets
// 401:
//
//	GET  /publication/destinations   destinations the caller may publish to
//	GET  /publication/nodes          nodes a direct publication may run on
//	GET  /publication/intents        the caller's publications, newest first (?standalone=1: no pack files)
//	POST   /publication/intents        {downloadId, accountId, logicalId}
//	POST   /publication/direct         {magnet, infoHash, fileIndex, accountId, logicalId, targetNodeId?}
//	DELETE /publication/intents/:id    cancel while staged or publishing
//	POST   /publication/intents/:id/seed   keep seeding from Drive (direct only)
//	DELETE /publication/intents/:id/seed   stop seeding from Drive
//	PUT    /publication/intents/:id/archive   archive (parks a Drive seed)
//	DELETE /publication/intents/:id/archive   unarchive (resumes it)
//
// plus the pack routes (registerPublicationPacks) and the batch routes
// (registerPublicationBatch) when their dependencies are set.
func RegisterPublicationUser(g *gin.RouterGroup, deps PublicationUserDeps) {
	p := g.Group("/publication", publicationCaller(deps.UserOf))
	view := func(in publicationintent.Intent) publicationView { return viewOf(in, deps.Progress) }
	p.GET("/destinations", func(c *gin.Context) {
		list, err := deps.Destinations.GrantedTo(c.Request.Context(), c.GetInt64(publicationUserKey))
		if err != nil {
			publicationInternal(c, err)
			return
		}
		c.JSON(http.StatusOK, list)
	})
	p.GET("/intents", deps.Curtain.judge, func(c *gin.Context) { listPublicationIntents(c, deps) })
	p.POST("/intents", func(c *gin.Context) {
		var req struct {
			DownloadID int    `json:"downloadId"`
			AccountID  string `json:"accountId"`
			LogicalID  string `json:"logicalId"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, errInvalidPublication)
			return
		}
		in, err := deps.Publisher.PublishDownload(c.Request.Context(), c.GetInt64(publicationUserKey), req.DownloadID, req.AccountID, req.LogicalID)
		if err != nil {
			respondPublication(c, err)
			return
		}
		c.JSON(http.StatusCreated, view(in))
	})
	p.POST("/direct", func(c *gin.Context) { publishDirect(c, deps, view) })
	if deps.Nodes != nil {
		registerPublicationNodes(p, deps)
	}
	if deps.Packs != nil {
		registerPublicationPacks(p, deps, view)
		registerPackTorrent(p, deps)
		if seeds, ok := deps.Seeds.(packSeeds); ok {
			registerPackSeed(p, seeds)
		}
	}
	if deps.Batches.Runner != nil && deps.Batches.Validate != nil {
		registerPublicationBatch(p, deps)
	}
	if deps.Seeds != nil {
		registerPublicationSeed(p, deps.Seeds, view)
	}
	if deps.Archive != nil {
		registerPublicationArchive(p, deps.Archive, view)
	}
	if deps.Files != nil {
		registerPublicationFiles(p, *deps.Files)
	}
	p.DELETE("/intents/:id", func(c *gin.Context) {
		ctx, owner, id := c.Request.Context(), c.GetInt64(publicationUserKey), c.Param("id")
		var in publicationintent.Intent
		var err error
		if store, ok := deps.Intents.(*publicationintent.Store); ok && deps.PrimaryProgress != nil {
			n, _ := deps.PrimaryProgress.BytesRead(id)
			in, err = store.CancelSample(ctx, owner, id, n)
		} else {
			in, err = deps.Intents.Cancel(ctx, owner, id)
		}
		switch {
		case errors.Is(err, publicationintent.ErrNotFound):
			httpshared.RespondErrorMessage(c, http.StatusNotFound, "publication not found")
		case errors.Is(err, publicationintent.ErrConflict):
			httpshared.RespondErrorMessage(c, http.StatusConflict, "the publication can no longer be cancelled")
		case err != nil:
			publicationInternal(c, err)
		default:
			c.JSON(http.StatusOK, view(in))
		}
	})
}

func listPublicationIntents(c *gin.Context, deps PublicationUserDeps) {
	list, err := ownerIntents(c, deps)
	if err != nil {
		publicationInternal(c, err)
		return
	}
	hashes := make([]string, 0, len(list))
	for _, in := range list {
		hashes = append(hashes, in.AssetVersion)
	}
	domains, err := deps.domains(c, hashes)
	if err != nil {
		publicationInternal(c, err)
		return
	}
	out := make([]publicationView, 0, len(list))
	for _, in := range list {
		v := viewOf(in, deps.Progress)
		v.TrackerDomains = domains[in.AssetVersion]
		out = append(out, v)
	}
	c.JSON(http.StatusOK, out)
}

// ownerIntents lists the caller's publications; ?standalone=1 leaves the
// pack files out (the page lists packs through /packs).
func ownerIntents(c *gin.Context, deps PublicationUserDeps) ([]publicationintent.Intent, error) {
	user := c.GetInt64(publicationUserKey)
	visible, err := deps.Curtain.visibleIntents(c, "")
	if err != nil {
		return nil, err
	}
	if deps.Packs != nil && c.Query("standalone") == "1" {
		return deps.Packs.ForOwnerStandalone(c.Request.Context(), user, publicationintent.MaxOwnerList, visible)
	}
	return deps.Intents.ForOwner(c.Request.Context(), user, publicationintent.MaxOwnerList, visible)
}

func publishDirect(c *gin.Context, deps PublicationUserDeps, view func(publicationintent.Intent) publicationView) {
	var req struct {
		Magnet    string `json:"magnet"`
		InfoHash  string `json:"infoHash"`
		FileIndex int    `json:"fileIndex"`
		AccountID string `json:"accountId"`
		LogicalID string `json:"logicalId"`
		// Seed asks to keep seeding from Drive once published (optional).
		Seed bool `json:"seed"`
		// TargetNodeID picks the node that runs it ("" = automatic).
		TargetNodeID string `json:"targetNodeId"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, errInvalidPublication)
		return
	}
	in, err := deps.Publisher.PublishDirect(c.Request.Context(), c.GetInt64(publicationUserKey), publicationrequest.DirectRequest{
		Magnet: req.Magnet, InfoHash: req.InfoHash, FileIndex: req.FileIndex, Account: req.AccountID, Logical: req.LogicalID,
		TargetNode: req.TargetNodeID})
	if err != nil {
		respondPublication(c, err)
		return
	}
	if req.Seed && deps.Seeds != nil {
		in = requestSeedAfterPublish(c, deps.Seeds, in)
	}
	c.JSON(http.StatusCreated, view(in))
}

const publicationUserKey = "publicationUserID"

func publicationCaller(userOf func(*gin.Context) (int64, bool)) gin.HandlerFunc {
	return func(c *gin.Context) {
		user, ok := userOf(c)
		if !ok || user <= 0 {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, "sign in to publish")
			c.Abort()
			return
		}
		c.Set(publicationUserKey, user)
		c.Next()
	}
}

// publicationView is what a user sees of an intent: no source path, no
// Drive file or revision id. The node that runs it is shown by name only
// (the names the nodes route already lists).
type publicationView struct {
	TrackerDomains []string  `json:"trackerDomains,omitempty"`
	ID             string    `json:"id"`
	State          string    `json:"state"`
	AccountID      string    `json:"accountId"`
	LogicalID      string    `json:"logicalId"`
	AssetID        string    `json:"assetId"`
	ContentSize    int64     `json:"contentSize"`
	Failure        string    `json:"failure,omitempty"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
	Name           string    `json:"name"`
	// SourceMode is "swarm" (fetched straight from peers) or "local_seed"
	// (from a completed download); the path itself stays private.
	SourceMode    string `json:"sourceMode"`
	ProgressBytes *int64 `json:"progressBytes,omitempty"`
	// RateBps is the upload speed (bytes/s) while it runs, on any node.
	RateBps *int64 `json:"rateBps,omitempty"`
	// SeedRequested: the owner asked to keep seeding from Drive; Seeding:
	// the primary links a seeding download to it; SeedError: why it cannot
	// yet (retried every minute).
	SeedRequested bool   `json:"seedRequested"`
	Seeding       bool   `json:"seeding"`
	SeedError     string `json:"seedError,omitempty"`
	// ArchivedAt: set while the owner keeps the publication archived (its
	// Drive seed, if any, is parked: Seeding is false).
	ArchivedAt *time.Time `json:"archivedAt"`
	// NodeID runs the publication; TargetNodeID is set when the owner
	// picked that node ("" = automatic).
	NodeID       string `json:"nodeId"`
	TargetNodeID string `json:"targetNodeId,omitempty"`
}

func viewOf(in publicationintent.Intent, progress PublicationProgress) publicationView {
	v := publicationView{ID: in.ID, State: string(in.State), AccountID: in.TargetAccountID, LogicalID: in.DestinationID,
		AssetID: in.AssetID, ContentSize: in.ContentSize, Failure: in.Failure, CreatedAt: in.CreatedAt, UpdatedAt: in.UpdatedAt,
		Name: in.DisplayName, SourceMode: "local_seed",
		SeedRequested: in.SeedRequested, Seeding: in.SeedDownloadID != nil && !in.Archived(), SeedError: in.SeedError,
		ArchivedAt: in.ArchivedAt, NodeID: in.SourceNodeID, TargetNodeID: in.TargetNodeID}
	if publicationrequest.IsSwarmSource(in.SourcePath) {
		v.SourceMode = "swarm"
	}
	if progress != nil && (in.State == publicationintent.Staged || in.State == publicationintent.Publishing) {
		if n, ok := progress.BytesRead(in.ID); ok {
			v.ProgressBytes = &n
		}
		if r, ok := rateOf(progress, in.ID); ok {
			v.RateBps = &r
		}
	}
	return v
}

func respondPublication(c *gin.Context, err error) {
	if status, msg, ok := publicationErrorMessage(err); ok {
		httpshared.RespondErrorMessage(c, status, msg)
		return
	}
	publicationInternal(c, err)
}

// publicationErrorMessage is the status and user-facing text of a known
// publication refusal (false for anything else: an internal error).
func publicationErrorMessage(err error) (int, string, bool) {
	switch {
	case errors.Is(err, publicationrequest.ErrInvalid):
		return http.StatusBadRequest, errInvalidPublication, true
	case errors.Is(err, publicationrequest.ErrNotFound):
		return http.StatusNotFound, "download not found", true
	case errors.Is(err, publicationrequest.ErrNotReady):
		return http.StatusConflict, "the download is not a completed single file", true
	case errors.Is(err, publicationrequest.ErrDuplicate):
		return http.StatusConflict, "this file is already published to a destination with that name", true
	case errors.Is(err, publicationrequest.ErrUserFolder):
		return http.StatusConflict, "this username cannot name a folder in the private destination", true
	case errors.Is(err, publicationrequest.ErrSource):
		return http.StatusUnprocessableEntity, "this node cannot prove the file against its .torrent", true
	case errors.Is(err, publicationrequest.ErrNotAllowed):
		return http.StatusForbidden, "not allowed to publish to this destination", true
	case errors.Is(err, publicationrequest.ErrFinal):
		return http.StatusConflict, "this publication failed and cannot be retried", true
	case errors.Is(err, publicationrequest.ErrPrivate):
		return http.StatusConflict, "private torrents cannot be sent to Drive from this node", true
	case errors.Is(err, publicationrequest.ErrProtected):
		return http.StatusConflict, publicationintent.ProtectedSourceReason, true
	case errors.Is(err, publicationrequest.ErrOtherNode):
		return http.StatusConflict, "this file is already being published on another node", true
	case errors.Is(err, publicationrequest.ErrUnknownNode):
		return http.StatusConflict, "unknown node: pick another one or automatic", true
	case errors.Is(err, publicationrequest.ErrUnavailable):
		return http.StatusBadGateway, "the torrent's metadata could not be fetched", true
	case errors.Is(err, publicationrequest.ErrUnsupported):
		return http.StatusNotImplemented, "direct publication is not available on this node", true
	}
	return 0, "", false
}

func publicationInternal(c *gin.Context, err error) {
	if abortIfNoCurtain(c, err) {
		return
	}
	slog.ErrorContext(c.Request.Context(), "publication request failed", "err", err)
	httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "publication unavailable")
}

func (deps PublicationUserDeps) domains(c *gin.Context, hashes []string) (map[string][]string, error) {
	if source, ok := deps.Intents.(interface {
		TrackerDomains(context.Context, int64, []string) (map[string][]string, error)
	}); ok {
		return source.TrackerDomains(c.Request.Context(), c.GetInt64(publicationUserKey), hashes)
	}
	return nil, nil
}
