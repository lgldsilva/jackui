package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/publicationdrive"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationnodes"
)

// PublicationThrottles lists the Drive throttles pausing accounts' uploads
// on the nodes (publicationnodes.Store).
type PublicationThrottles interface {
	Throttles(ctx context.Context, accounts []string) ([]publicationnodes.Throttle, error)
}

// PublicationPacks lists and controls an owner's packs: the direct
// publications of one multi-file torrent to one destination, shown and
// handled as one unit (publicationintent.Store).
type PublicationPacks interface {
	Packs(ctx context.Context, owner int64, limit int, only []string) ([]publicationintent.PackSummary, error)
	PackPage(ctx context.Context, owner int64, k publicationintent.PackKey, f publicationintent.PackFilter, offset, limit int, only []string) ([]publicationintent.Intent, error)
	CancelPack(ctx context.Context, owner int64, k publicationintent.PackKey) (int64, error)
	RestagePack(ctx context.Context, owner int64, k publicationintent.PackKey) (int64, error)
	FilesOf(ctx context.Context, owner int64, hashes, only []string) ([]publicationintent.FileState, error)
	ForOwnerStandalone(ctx context.Context, owner int64, limit int, only []string) ([]publicationintent.Intent, error)
}

// publicationPackView is what a user sees of a pack.
type publicationPackView struct {
	// ReplacementStatus is the caller's own upload, never a tracker URL.
	ReplacementStatus string `json:"replacementStatus,omitempty"`

	TrackerDomains []string `json:"trackerDomains,omitempty"`
	InfoHash       string   `json:"infoHash"`
	AccountID      string   `json:"accountId"`
	LogicalID      string   `json:"logicalId"`
	Folder         string   `json:"folder"`
	Total          int      `json:"total"`
	Running        int      `json:"running"`
	Waiting        int      `json:"waiting"`
	Verified       int      `json:"verified"`
	Cancelled      int      `json:"cancelled"`
	Failed         int      `json:"failed"`
	Archived       int      `json:"archived"`
	// TotalBytes is every file's size, VerifiedBytes the published ones';
	// ProgressBytes adds what this node has read of the files it runs now
	// (absent: nothing runs here).
	TotalBytes    int64  `json:"totalBytes"`
	VerifiedBytes int64  `json:"verifiedBytes"`
	ProgressBytes *int64 `json:"progressBytes,omitempty"`
	// RateBps sums the speed of the files uploading now, on any node.
	RateBps       *int64    `json:"rateBps,omitempty"`
	SeedErrors    int       `json:"seedErrors"`
	SeedReason    string    `json:"seedReason,omitempty"`
	SeedPending   int       `json:"seedPending"`
	SeedRequested int       `json:"seedRequested"`
	Seeding       int       `json:"seeding"`
	Nodes         []string  `json:"nodes"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
	// Throttled*: Drive throttles the pack's account on one of its nodes
	// (a rate limit or the daily upload quota): that node's uploads to the
	// account wait until then; nothing failed.
	ThrottledUntil *time.Time `json:"throttledUntil,omitempty"`
	ThrottleReason string     `json:"throttleReason,omitempty"`
	ThrottledNode  string     `json:"throttledNode,omitempty"`
}

// withThrottle marks v with the first running throttle (soonest end first)
// of its account on one of its nodes.
func (v *publicationPackView) withThrottle(list []publicationnodes.Throttle) {
	for _, th := range list {
		if th.AccountID != v.AccountID || !slices.Contains(v.Nodes, th.NodeID) {
			continue
		}
		until := th.Until
		v.ThrottledUntil, v.ThrottleReason, v.ThrottledNode = &until, th.Reason, th.NodeID
		return
	}
}

// packThrottles looks up the throttles of the packs' accounts (the caller's
// own: never another user's). A failed lookup only hides the notice.
func packThrottles(c *gin.Context, src PublicationThrottles, list []publicationintent.PackSummary) []publicationnodes.Throttle {
	if src == nil || len(list) == 0 {
		return nil
	}
	accounts := []string{}
	for _, p := range list {
		if !slices.Contains(accounts, p.AccountID) && len(accounts) < publicationnodes.MaxThrottleAccounts {
			accounts = append(accounts, p.AccountID)
		}
	}
	out, err := src.Throttles(c.Request.Context(), accounts)
	if err != nil {
		slog.WarnContext(c.Request.Context(), "publication: listing Drive throttles failed", "err", err)
		return nil
	}
	return out
}

func packViewOf(p publicationintent.PackSummary, progress PublicationProgress) publicationPackView {
	v := publicationPackView{InfoHash: p.InfoHash, AccountID: p.AccountID, LogicalID: p.LogicalID, Folder: p.Folder,
		Total: p.Total, Running: p.Running, Waiting: p.Waiting, Verified: p.Verified, Cancelled: p.Cancelled, Failed: p.Failed,
		Archived: p.Archived, TotalBytes: p.TotalBytes, VerifiedBytes: p.VerifiedBytes, SeedRequested: p.SeedRequested,
		Seeding: p.Seeding, SeedPending: p.SeedPending, SeedErrors: p.SeedErrors, SeedReason: p.SeedReason, Nodes: p.Nodes, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
	if progress == nil {
		return v
	}
	var live, rate int64
	seen, rated := false, false
	for _, id := range p.RunningIDs {
		if n, ok := progress.BytesRead(id); ok {
			live += n
			seen = true
		}
		if r, ok := rateOf(progress, id); ok {
			rate += r
			rated = true
		}
	}
	if seen {
		v.ProgressBytes = &live
	}
	if rated {
		v.RateBps = &rate
	}
	return v
}

// errInvalidPack answers a malformed pack request.
const errInvalidPack = "invalid pack request"

// packPageLimit is the default page size of a pack's file list.
const packPageLimit = 50

// registerPublicationPacks mounts (the pack is named by its torrent in the
// path and its destination in the query or body):
//
//	POST /publication/files/lookup                {infoHashes}: every file of these torrents the caller publishes
//	GET  /publication/packs                       the caller's packs
//	GET  /publication/packs/:hash/intents         ?accountId&logicalId&filter&offset&limit: one page of its files
//	POST /publication/packs/:hash/cancel          {accountId, logicalId}: cancel every file still pending
//	POST /publication/packs/:hash/resume          {accountId, logicalId}: stage every cancelled file again
func registerPublicationPacks(p *gin.RouterGroup, deps PublicationUserDeps, view func(publicationintent.Intent) publicationView) {
	packs := deps.Packs
	p.POST("/files/lookup", deps.Curtain.judge, func(c *gin.Context) { lookupPublishedFiles(c, packs, deps.Curtain) })
	p.GET("/packs", deps.Curtain.judge, func(c *gin.Context) {
		visible, err := deps.Curtain.visibleIntents(c, "")
		if err != nil {
			publicationInternal(c, err)
			return
		}
		list, err := packs.Packs(c.Request.Context(), c.GetInt64(publicationUserKey), publicationintent.MaxPacks, visible)
		if err != nil {
			publicationInternal(c, err)
			return
		}
		hashes := make([]string, 0, len(list))
		for _, pk := range list {
			hashes = append(hashes, pk.InfoHash)
		}
		domains, err := deps.domains(c, hashes)
		if err != nil {
			publicationInternal(c, err)
			return
		}
		throttles := packThrottles(c, deps.Throttles, list)
		out := make([]publicationPackView, 0, len(list))
		for _, pk := range list {
			v := packViewOf(pk, deps.Progress)
			v.TrackerDomains = domains[pk.InfoHash]
			var old metainfo.Hash
			if deps.PackTorrents != nil && old.FromHexString(pk.InfoHash) == nil {
				v.ReplacementStatus = deps.PackTorrents.ReplacementStatus(old, c.GetInt64(publicationUserKey))
			}
			v.withThrottle(throttles)
			out = append(out, v)
		}
		c.JSON(http.StatusOK, out)
	})
	p.GET("/packs/:hash/intents", deps.Curtain.judge, func(c *gin.Context) {
		key := publicationintent.PackKey{InfoHash: strings.ToLower(c.Param("hash")), AccountID: c.Query("accountId"), LogicalID: c.Query("logicalId")}
		filter := publicationintent.PackFilter(c.DefaultQuery("filter", string(publicationintent.PackAll)))
		offset, okOffset := queryInt(c, "offset", 0)
		limit, okLimit := queryInt(c, "limit", packPageLimit)
		if !okOffset || !okLimit {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, errInvalidPack)
			return
		}
		visible, err := deps.Curtain.visibleIntents(c, key.InfoHash)
		if err != nil {
			publicationInternal(c, err)
			return
		}
		list, err := packs.PackPage(c.Request.Context(), c.GetInt64(publicationUserKey), key, filter, offset, limit, visible)
		if errors.Is(err, publicationintent.ErrInvalid) {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, errInvalidPack)
			return
		}
		if err != nil {
			publicationInternal(c, err)
			return
		}
		out := make([]publicationView, 0, len(list))
		for _, in := range list {
			out = append(out, view(in))
		}
		c.JSON(http.StatusOK, out)
	})
	cancel := packs.CancelPack
	if store, ok := packs.(*publicationintent.Store); ok && deps.PrimaryProgress != nil {
		cancel = func(ctx context.Context, owner int64, k publicationintent.PackKey) (int64, error) {
			return store.CancelPackSample(ctx, owner, k, deps.PrimaryProgress.BytesRead)
		}
	}
	p.POST("/packs/:hash/cancel", func(c *gin.Context) { packUpdate(c, false, nil, cancel, "cancelled") })
	// Resuming stages uploads again: like asking again for one file, only
	// while the caller still holds a grant on the destination.
	p.POST("/packs/:hash/resume", func(c *gin.Context) { packUpdate(c, true, deps.Destinations, packs.RestagePack, "resumed") })
}

type grantSource interface {
	GrantedTo(ctx context.Context, user int64) ([]publicationdrive.UserDestination, error)
}

// granted reports whether user holds a grant on (account, logical).
func granted(ctx context.Context, src grantSource, user int64, account, logical string) (bool, error) {
	list, err := src.GrantedTo(ctx, user)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(list, func(d publicationdrive.UserDestination) bool {
		return d.AccountID == account && d.LogicalID == logical
	}), nil
}

// packUpdate runs fn on the pack named by the path and body; with needGrant,
// only for a destination the caller still holds a grant on.
func packUpdate(c *gin.Context, needGrant bool, grants grantSource, fn func(context.Context, int64, publicationintent.PackKey) (int64, error), field string) {
	var req struct {
		AccountID string `json:"accountId"`
		LogicalID string `json:"logicalId"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, errInvalidPack)
		return
	}
	key := publicationintent.PackKey{InfoHash: strings.ToLower(c.Param("hash")), AccountID: req.AccountID, LogicalID: req.LogicalID}
	if needGrant {
		ok, err := grants != nil, error(nil)
		if ok {
			ok, err = granted(c.Request.Context(), grants, c.GetInt64(publicationUserKey), req.AccountID, req.LogicalID)
		}
		if err != nil {
			publicationInternal(c, err)
			return
		}
		if !ok { // no grant source at all refuses too (fail closed)
			httpshared.RespondErrorMessage(c, http.StatusForbidden, "not allowed to publish to this destination")
			return
		}
	}
	n, err := fn(c.Request.Context(), c.GetInt64(publicationUserKey), key)
	if errors.Is(err, publicationintent.ErrInvalid) {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, errInvalidPack)
		return
	}
	if err != nil {
		publicationInternal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{field: n})
}

// queryInt reads a non-negative integer query parameter (def when absent).
func queryInt(c *gin.Context, name string, def int) (int, bool) {
	raw, ok := c.GetQuery(name)
	if !ok {
		return def, true
	}
	n, err := strconv.Atoi(raw)
	return n, err == nil && n >= 0
}
