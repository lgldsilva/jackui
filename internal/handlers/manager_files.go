package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// ManagerFilesList serves GET /api/downloads/manager/files: the caller's
// individual FILES across every place JackUI keeps them —
//
//   - kind "local": the user's downloads-store rows. A whole-torrent row
//     (FileIndexWholeTorrent) EXPANDS into one item per torrent file via live
//     streamer metadata; a concrete fileIndex lists only the selected file;
//     an inactive whole torrent without live metadata keeps a single fallback
//     item. Seed-only rows (keep_seeding: Drive publications seeded back) and
//     archived rows are excluded, and the same hidden curtain as
//     GET /api/downloads drops hidden seed-only downloads.
//   - kind "stream": the user's favourites whose torrent is LIVE right now,
//     expanded to individual files via live metadata, under the same lists
//     permission GET /api/stream/favorites asks (again read from the
//     middleware's decision for this request). Inactive favourites
//     (no live torrent) contribute nothing — the manager lists files, not
//     bookmarks; a favourite whose info_hash is already represented by a
//     local or drive item is NOT repeated (dedupe), and hash-less favourites
//     are skipped (no swarm identity, no files).
//   - kind "drive": the user's publication intents (the same rows
//     GET /api/publication/intents lists, pack members AND standalone
//     publications), each carrying accountId + logicalId so the client can
//     match same-hash packs. Archived intents are excluded. The source
//     answers to the same permission that route does (the active policy's
//     drive decision; a paired-device token never sees it), read from the
//     access middleware's decision for THIS request — no extra queries. No
//     raw secrets (source paths, Drive object/revision ids, magnets) ever
//     leave.
//
// Every source is read through bounded keyset paging (not the List/ForOwner
// 5000/500-row caps) and live metadata is resolved once per unique info hash
// — no N+1. Search runs BEFORE pagination; ordering is stable
// (kind, name, id) so a cursor never skips or repeats an item.
func ManagerFilesList(deps ManagerFilesDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, _, ok := auth.UserIDFromCtx(c)
		if !ok {
			httpshared.RespondErrorMessage(c, http.StatusUnauthorized, "sign in to list files")
			return
		}
		limit, ok := managerLimit(c)
		if !ok {
			return
		}
		// The OpenAPI contract bounds search at 256 CHARACTERS: count runes,
		// not bytes, or a valid UTF-8 name is rejected for its encoding.
		if utf8.RuneCountInString(strings.TrimSpace(c.Query("search"))) > managerSearchMax {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "search is too long")
			return
		}
		cursor, ok := managerCursor(c)
		if !ok {
			return
		}
		ctx := c.Request.Context()
		items, err := managerCollect(ctx, c, deps, userID)
		if err != nil {
			if httpshared.AbortIfClientGone(c, err) || abortIfNoCurtain(c, err) {
				return
			}
			slog.ErrorContext(ctx, "manager: listing sources failed", "err", err)
			httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "failed to list files")
			return
		}
		c.JSON(http.StatusOK, managerPageResponse(c, items, limit, cursor))
	}
}

// ManagerFile is one file row of the manager listing. IDs are stable across
// polls: "local:<downloadId>[:<fileIndex>]", "stream:<infoHash>[:<fileIndex>]"
// and "drive:<intentId>".
type ManagerFile struct {
	ID            string     `json:"id"`
	Kind          string     `json:"kind"`
	DownloadID    *int       `json:"downloadId,omitempty"`    // kind local
	PublicationID string     `json:"publicationId,omitempty"` // kind drive
	InfoHash      string     `json:"infoHash"`
	FileIndex     *int       `json:"fileIndex,omitempty"`
	Name          string     `json:"name"`
	Size          int64      `json:"size"`
	Downloaded    int64      `json:"downloaded,omitempty"`
	Progress      float64    `json:"progress,omitempty"` // 0..1; drive: 1 once verified
	Status        string     `json:"status"`
	CompletedAt   *time.Time `json:"completedAt,omitempty"`
	// Drive-only live upload counters (the same progress the publication
	// routes report): bytes this node has read of the file and its upload
	// speed while it runs. ETA is computed client-side from rateBps.
	ProgressBytes *int64 `json:"progressBytes,omitempty"`
	RateBps       *int64 `json:"rateBps,omitempty"`
	// Drive-only pack matching: with the same infoHash, accountId+logicalId
	// identify the pack (destination) the file belongs to.
	AccountID string `json:"accountId,omitempty"`
	LogicalID string `json:"logicalId,omitempty"`
}

// ManagerFilesDeps are the sources the manager listing reads. Every source
// is optional (nil = that kind is absent); each one is scoped to the caller
// by the handler.
type ManagerFilesDeps struct {
	// Downloads pages the user's download rows in bounded keyset reads.
	Downloads ManagerDownloadRows
	// Favorites lists the user's stream favourites (non-hidden).
	Favorites ManagerFavoriteRows
	// Intents pages the user's publication intents (the implementation never
	// returns archived rows).
	Intents ManagerIntentRows
	// Progress reports the node's live Drive upload counters for intent ids
	// (nil: no progressBytes/rateBps on drive items). Same dependency the
	// publication routes use.
	Progress PublicationProgress
	// Meta answers live torrent metadata per info hash (nil = nothing is
	// live, whole torrents keep their single fallback).
	Meta ManagerTorrentMeta
	// Hidden assembles the hidden-curtain filter for local rows (nil = no
	// curtain is applied; the curtain sources already scope per user).
	Hidden func(*gin.Context, int) (hiddenDownloadFilter, error)
	// Destinations tells where the Drive destinations are mounted, so a folder
	// hidden on the mount hides its Drive copies too (nil = not judged).
	Destinations ManagerDriveDestinations
	// Known answers names and files of torrents that are not live, for the
	// curtain over Drive copies.
	Known ManagerKnownTorrents
}

// ManagerDownloadRows pages download rows: rows with ID > afterID, at most
// limit, for one owner. downloads.Store implements it via OwnerRowsAfter.
type ManagerDownloadRows interface {
	OwnerRowsAfter(ctx context.Context, userID int, afterID int64, limit int) ([]downloads.Download, error)
}

// ManagerFavoriteRows is the favourites listing the manager consumes
// (streamer.FavoritesStore implements it).
type ManagerFavoriteRows interface {
	List(ctx context.Context, userID int, includeAll, includeHidden bool) ([]streamer.Favorite, error)
}

// ManagerIntentRows pages publication intents (ID-keyed keyset, archived
// rows never returned). publicationintent.Store implements it via
// OwnerRowsAfter.
type ManagerIntentRows interface {
	// OwnerIdentities lists every one of them, archived ones included: a copy
	// may tell that another of the same torrent is hidden.
	PublicationIdentities
	OwnerRowsAfter(ctx context.Context, owner int64, afterID string, limit int) ([]publicationintent.Intent, error)
}

// ManagerTorrentMeta answers live per-torrent metadata (files, progress).
type ManagerTorrentMeta interface {
	Info(infoHash string) (*streamer.TorrentInfo, bool)
}

const (
	// managerLimitDefault / managerLimitMax bound ?limit.
	managerLimitDefault = 50
	managerLimitMax     = 200
	// managerDownloadsPageSize / managerIntentsPageSize bound each keyset
	// read; both sources are paged to EXHAUSTION (no truncation cap) with a
	// keyset-advance guard and a context check per page.
	managerDownloadsPageSize = 1000
	managerIntentsPageSize   = 500

	managerKindDrive  = "drive"
	managerKindLocal  = "local"
	managerKindStream = "stream"
)

// managerPermKey mirrors the context key the access middleware
// (internal/access/http.go) uses to publish the active policy's decision for
// the request.
const managerPermKey = "access.permissions"

// managerPermAllows reports whether the ACTIVE policy this request already
// passed grants the operation the mirrored direct route asks for
// (/api/publication/* asks drive, /api/stream/favorites asks lists). The
// decision is only in the context while the policy is active; without it the
// legacy rules are in force and the direct routes pass, so the manager passes
// too. Fail closed: a published decision that cannot be read grants nothing.
func managerPermAllows(c *gin.Context, key string) bool {
	granted, ok := c.Get(managerPermKey)
	if !ok {
		return true // policy inactive: the mirrored routes answer to legacy rules
	}
	perms, ok := granted.(map[string]bool)
	return ok && perms[key]
}

// errManagerPagingStuck fires when a source keeps answering full keyset
// pages without advancing the cursor — the loop is cut instead of spinning.
var errManagerPagingStuck = errors.New("manager: source paging did not advance")

// managerCollect gathers every visible item from every source.
func managerCollect(ctx context.Context, c *gin.Context, deps ManagerFilesDeps, userID int) ([]ManagerFile, error) {
	var items []ManagerFile
	// One live-metadata resolution per unique info hash, shared by the local
	// and stream sources (the no-N+1 guarantee).
	meta := &managerMetaCache{inner: deps.Meta, resolved: map[string]*streamer.TorrentInfo{}}
	// represented holds the info hashes local/drive items already cover, so
	// stream favourites of the same torrent are not listed twice.
	represented := map[string]bool{}

	// One curtain assembly per request (shared by the local rows and the
	// stream favourites; the favourites listing already honours hidden
	// folders itself, this adds the identity curtain by hash/torrent name).
	// This route is classified "downloads", but two of its sources mirror
	// routes with their own permission. Both answers come from the decision
	// the access middleware already published for this request — no extra
	// queries — and a paired-device token never sees publications at all
	// (the policy's device ceiling strips drive; the explicit guard holds
	// even while the policy is off).
	claims, _ := auth.ClaimsFromCtx(c)
	driveOK := (claims == nil || claims.AMR != auth.AMRDevice) && managerPermAllows(c, access.Drive)
	listsOK := managerPermAllows(c, access.Lists)
	dests := deps.Destinations
	if deps.Intents == nil || !driveOK {
		dests = nil // no Drive copy to judge: its registry must not fail this list
	}
	filter, err := managerHiddenFilter(deps, c, userID)
	if err != nil {
		return nil, err
	}
	hidden, err := newManagerCurtain(ctx, filter, dests, deps.Known)
	if err != nil {
		return nil, err
	}
	if deps.Downloads != nil {
		local, err := managerCollectDownloads(ctx, deps.Downloads, userID, meta, represented, hidden)
		if err != nil {
			return nil, err
		}
		items = append(items, local...)
	}
	if deps.Intents != nil && driveOK {
		drive, err := managerCollectIntents(ctx, int64(userID), deps.Intents, deps.Progress, represented, hidden)
		if err != nil {
			return nil, err
		}
		items = append(items, drive...)
	}
	if deps.Favorites != nil && listsOK {
		stream, err := managerCollectStreams(ctx, deps.Favorites, userID, meta, represented, hidden.curtain)
		if err != nil {
			return nil, err
		}
		items = append(items, stream...)
	}
	return items, nil
}

// managerCollectDownloads pages the user's download rows to exhaustion and
// renders them. The curtain drops each ROW BEFORE expansion — the
// hidden_local_paths prefixes and the row's own name only exist on the row,
// not on the expanded per-file items — but every row, hidden ones included,
// still marks its hash as represented: the dedupe must survive the curtain
// or the same torrent would come back as a stream favourite, and a partial
// row's hash must stay represented so the stream expansion cannot leak the
// files the user did not select.
func managerCollectDownloads(ctx context.Context, src ManagerDownloadRows, userID int, meta ManagerTorrentMeta, represented map[string]bool, hidden *managerCurtain) ([]ManagerFile, error) {
	var items []ManagerFile
	var after int64
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := src.OwnerRowsAfter(ctx, userID, after, managerDownloadsPageSize)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			return items, nil
		}
		prev := after
		for _, d := range page {
			after = int64(d.ID)
			represented[strings.ToLower(d.InfoHash)] = true
			if hidden.hidesRow(d) {
				continue
			}
			items = append(items, managerLocalItems(d, meta, hidden)...)
		}
		if len(page) < managerDownloadsPageSize {
			return items, nil
		}
		// A full page that did not advance the keyset would loop forever.
		if after <= prev {
			return nil, errManagerPagingStuck
		}
	}
}

// managerCollectIntents pages the user's publication intents to exhaustion
// (archived rows are skipped here as well as in the store query: defence in
// depth). The curtain needs the download rows, so it runs after them; a hidden
// intent still marks its hash as represented, like a hidden row does.
func managerCollectIntents(ctx context.Context, owner int64, src ManagerIntentRows, progress PublicationProgress, represented map[string]bool, hidden *managerCurtain) ([]ManagerFile, error) {
	if !hidden.empty() {
		all, err := src.OwnerIdentities(ctx, owner, "")
		if err != nil {
			return nil, err
		}
		if err := hidden.learnAll(ctx, all); err != nil {
			return nil, err
		}
	}
	rows, err := managerIntentRows(ctx, owner, src)
	if err != nil {
		return nil, err
	}
	// Again: a copy created meanwhile may tell about those read before it.
	if err := hidden.learnAll(ctx, rows); err != nil {
		return nil, err
	}
	return managerDriveItems(rows, progress, represented, hidden), nil
}

// managerIntentRows reads every page of the user's publications.
func managerIntentRows(ctx context.Context, owner int64, src ManagerIntentRows) ([]publicationintent.Intent, error) {
	var rows []publicationintent.Intent
	var after string
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := src.OwnerRowsAfter(ctx, owner, after, managerIntentsPageSize)
		if err != nil {
			return nil, err
		}
		rows = append(rows, page...)
		if len(page) < managerIntentsPageSize {
			return rows, nil
		}
		prev := after
		after = page[len(page)-1].ID
		if after == prev {
			return nil, errManagerPagingStuck
		}
	}
}

func managerDriveItems(page []publicationintent.Intent, progress PublicationProgress, represented map[string]bool, hidden *managerCurtain) []ManagerFile {
	var items []ManagerFile
	for _, in := range page {
		if in.Archived() {
			continue // archived publications are invisible everywhere else too
		}
		represented[strings.ToLower(in.AssetVersion)] = true
		if !hidden.hidesIntent(in) {
			items = append(items, managerDriveItem(in, progress))
		}
	}
	return items
}

// managerCollectStreams renders the user's LIVE favourites: hash-less ones
// are skipped (no swarm identity) and so are hashes local/drive already
// represent. Each favourite that yields items marks its hash represented,
// so two favourites of the same torrent do not double-list it. The hidden
// curtain applies to the favourite's own identity — torrent name OR hash —
// so a favourite hidden by name (with or without a hash) never expands.
func managerCollectStreams(ctx context.Context, src ManagerFavoriteRows, userID int, meta ManagerTorrentMeta, represented map[string]bool, curtain streamer.HiddenCurtain) ([]ManagerFile, error) {
	favs, err := src.List(ctx, userID, false, false)
	if err != nil {
		return nil, err
	}
	var items []ManagerFile
	for _, fav := range favs {
		hash := strings.ToLower(strings.TrimSpace(fav.InfoHash))
		if curtainHidden(hash, fav.Name, curtain) {
			continue
		}
		if hash == "" || represented[hash] {
			continue // no swarm identity, or already listed as local/drive
		}
		streamItems := managerStreamItems(fav, meta)
		if len(streamItems) == 0 {
			continue
		}
		represented[hash] = true
		items = append(items, streamItems...)
	}
	return items, nil
}

// managerHiddenFilter assembles the curtain when a Hidden hook is wired.
