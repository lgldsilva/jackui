package handlers

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/ai"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/diskutil"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lh "github.com/lgldsilva/jackui/internal/handlers/local"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/renamer"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/tmdb"
	"github.com/lgldsilva/jackui/internal/transfer"
)

const (
	errDownloadNotFound = "download not found"
)

// errPromoteNotFound lets the single promote answer 404 for a missing row while
// every other promotePreparePlan failure stays a 400.
var errPromoteNotFound = errors.New(errDownloadNotFound)

// errPromoteDriveSeed refuses to promote a row seeding a Drive publication:
// its file IS the copy on the rclone mount, and the move would delete it.
var errPromoteDriveSeed = errors.New("this download seeds a Drive publication; stop the seed first")

// errPromoteNotWhole refuses to move a folder that holds a hidden one: that one
// would go along to a destination other people see.
var errPromoteNotWhole = errors.New("this folder cannot be promoted as a whole")

var errPromoteLinked = errors.New("linked files cannot be promoted")

// errPromoteRevoked: the account lost the right to promote while the copy
// waited. Nothing is moved, and the pending entry is kept.
var errPromoteRevoked = errors.New("this account may no longer promote")

// promoteCheckTimeout bounds one policy answer about a queued promotion.
const promoteCheckTimeout = 10 * time.Second

// stillAllowed asks again when a copy is about to start: it may have waited in
// the transfer queue long after whatever was checked.
func (o *promoteOpts) stillAllowed() error {
	if o.allowed == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), promoteCheckTimeout)
	defer cancel()
	ok, err := o.allowed(ctx, o.userID)
	if err != nil {
		return fmt.Errorf("permission to promote unknown: %w", err)
	}
	if !ok {
		return errPromoteRevoked
	}
	return nil
}

// promoteReq is the body of POST /api/downloads/:id/promote and of the batch handler.
// targetSubdir is relative to sharedDir; validated against path traversal.
type promoteReq struct {
	KeepSeeding  bool   `json:"keepSeeding"`
	TargetSubdir string `json:"targetSubdir"`
	TargetBase   string `json:"targetBase"` // empty = sharedDir (default)
	RenameIA     bool   `json:"renameIA"`
	// Batch only:
	IDs []int `json:"ids"`
}

// PromoteDeps bundles the shared dependencies of the promote handlers
// (DownloadsPromote/DownloadsPromoteBatch). Passed as one struct so the handler
// factories stay within the ≤7-parameter limit (S107) — the wiring in cmd/server
// injects it, mirroring the existing promoteOpts/previewDeps pattern.
type PromoteDeps struct {
	Store      *downloads.Store
	Streamer   *streamer.Streamer
	AIClient   *ai.Client
	TMDBClient *tmdb.Client
	SharedDir  string
	Dests      []httpshared.PromoteDest
	Tracker    *transfer.Tracker
	Pending    *transfer.Store
	Cfg        *config.Config
	// Allowed is the access policy's question about the account, asked again
	// when a queued copy starts; nil allows everything (authentication off).
	Allowed func(ctx context.Context, userID int) (bool, error)
	// Hidden assembles the curtain GET /api/downloads honours. A download it
	// hides is not found here either, so its name is never sent to the AI
	// provider or TMDB; nil hides nothing.
	Hidden func(c *gin.Context, userID int) (hiddenDownloadFilter, error)
	// HiddenNow reads the curtain again when a queued copy starts, unless the
	// request revealed hidden items; nil hides nothing.
	HiddenNow func(ctx context.Context, userID int) (hiddenDownloadFilter, error)
}

// hidden is the caller's curtain; false once the request was refused because it
// could not be read.
func (d PromoteDeps) hidden(c *gin.Context, userID int) (hiddenDownloadFilter, bool) {
	if d.Hidden == nil {
		return hiddenDownloadFilter{}, true
	}
	filter, err := d.Hidden(c, userID)
	return filter, !abortIfNoCurtain(c, err)
}

// BuildPromoteDests returns the full list of promote destinations: sharedDir
// is always first ("Biblioteca"), followed by any configured extras.
func BuildPromoteDests(sharedDir string, extra []httpshared.PromoteDest) []httpshared.PromoteDest {
	dests := []httpshared.PromoteDest{}
	if sharedDir != "" {
		dests = append(dests, httpshared.PromoteDest{Name: "Biblioteca", Path: sharedDir})
	}
	dests = append(dests, extra...)
	return dests
}

// DownloadsPromote handles POST /api/downloads/:id/promote — moves a completed
// download to sharedDir (optionally into targetSubdir). Body:
//
//	{ "keepSeeding": bool, "targetSubdir": "movies/2026", "targetBase": "/mnt/gdrive/media" }
//
// Empty targetSubdir = destination root. Empty targetBase = sharedDir (default).
// Missing subfolders are created (os.MkdirAll). Anti-traversal validation.
func DownloadsPromote(d PromoteDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrInvalidID)
			return
		}
		if d.SharedDir == "" {
			httpshared.RespondErrorMessage(c, http.StatusConflict, httpshared.ErrSharedDirNotConfig)
			return
		}
		var req promoteReq
		_ = c.ShouldBindJSON(&req)

		base, err := httpshared.ResolveTargetBase(req.TargetBase, d.SharedDir, d.Dests)
		if err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}

		userID, _, _ := auth.UserIDFromCtx(c)
		hidden, ok := d.hidden(c, userID)
		if !ok {
			return
		}
		o := &promoteOpts{allowed: d.Allowed, hidden: hidden, hiddenNow: d.HiddenNow, revealed: middleware.IsRevealHidden(c), reqCtx: c.Request.Context(), store: d.Store, s: d.Streamer, aiClient: d.AIClient, tmdbClient: d.TMDBClient, sharedDir: base, userID: userID, id: id, targetSubdir: req.TargetSubdir, keepSeeding: req.KeepSeeding, renameIA: req.RenameIA, tracker: d.Tracker, pending: d.Pending, concMode: transferMode(d.Cfg)}
		plan, err := promotePreparePlan(o)
		if err != nil {
			status := http.StatusBadRequest
			switch {
			case errors.Is(err, errPromoteNotFound):
				status = http.StatusNotFound
			case errors.Is(err, errPromoteDriveSeed), errors.Is(err, errPromoteLinked):
				status = http.StatusConflict
			}
			httpshared.RespondError(c, status, err)
			return
		}
		if plan != nil {
			// Copy runs in the background (transfer pool) → reply immediately.
			if err := submitPromotePlans(o, d.Tracker, []*promotePlan{plan})[id]; err != nil {
				httpshared.RespondError(c, http.StatusInternalServerError, err)
				return
			}
		}
		// Optimistic return: file_path still points at the original until the copy
		// finishes (the list reflects the destination once the dock job completes).
		updated, _ := d.Store.Get(c.Request.Context(), userID, id)
		c.JSON(http.StatusOK, updated)
	}
}

// DownloadsPromoteBatch handles POST /api/downloads/promote — promotes a list
// of downloads to the SAME targetSubdir. Body:
//
//	{ "ids": [1,2,3], "targetSubdir": "movies", "keepSeeding": false, "targetBase": "/mnt/gdrive/media" }
//
// Response: { "promoted": [<DownloadEntry>...], "failed": [{id, error}...] }
// Individual failures do not abort the batch — each item is attempted.
func DownloadsPromoteBatch(d PromoteDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		if d.SharedDir == "" {
			httpshared.RespondErrorMessage(c, http.StatusConflict, httpshared.ErrSharedDirNotConfig)
			return
		}
		req, base, ok := validateBatchReq(c, d.SharedDir, d.Dests)
		if !ok {
			return
		}
		userID, _, _ := auth.UserIDFromCtx(c)
		hidden, ok := d.hidden(c, userID)
		if !ok {
			return
		}
		promoted, failed := promoteBatchItems(&promoteOpts{allowed: d.Allowed, hidden: hidden, hiddenNow: d.HiddenNow, revealed: middleware.IsRevealHidden(c), reqCtx: c.Request.Context(), store: d.Store, s: d.Streamer, aiClient: d.AIClient, tmdbClient: d.TMDBClient, sharedDir: base, userID: userID, targetSubdir: req.TargetSubdir, keepSeeding: req.KeepSeeding, renameIA: req.RenameIA, tracker: d.Tracker, pending: d.Pending, concMode: transferMode(d.Cfg)}, req, d.Tracker)
		c.JSON(http.StatusOK, gin.H{"promoted": promoted, "failed": failed})
	}
}

func validateBatchReq(c *gin.Context, sharedDir string, dests []httpshared.PromoteDest) (*promoteReq, string, bool) {
	var req promoteReq
	if err := c.ShouldBindJSON(&req); err != nil {
		httpshared.RespondError(c, http.StatusBadRequest, err)
		return nil, "", false
	}
	if len(req.IDs) == 0 {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "empty ids")
		return nil, "", false
	}
	base, err := httpshared.ResolveTargetBase(req.TargetBase, sharedDir, dests)
	if err != nil {
		httpshared.RespondError(c, http.StatusBadRequest, err)
		return nil, "", false
	}
	return &req, base, true
}

// promoteBatchItems validates each item SYNCHRONOUSLY (errors come back in the
// response) and submits the valid ones for background copying. `promoted` is
// optimistic: it lists the accepted items (the copy runs in the Transfers
// panel); `failed` only carries the ones that failed validation. This keeps the
// response shape and avoids a 504 on a large synchronous copy.
func promoteBatchItems(o *promoteOpts, req *promoteReq, tr *transfer.Tracker) ([]downloads.Download, []gin.H) {
	promoted := []downloads.Download{}
	failed := []gin.H{}
	var plans []*promotePlan
	defer func() { unholdPlans(plans) }() // also when a later item panics
	for _, id := range req.IDs {
		o.id = id
		plan, err := promotePreparePlan(o)
		if err != nil {
			failed = append(failed, gin.H{"id": id, httpshared.ErrorField: err.Error()})
			continue
		}
		if plan == nil { // already at the destination — immediate success, no copy
			if d, _ := o.store.Get(o.readCtx(), o.userID, id); d != nil {
				promoted = append(promoted, *d)
			}
			continue
		}
		plans = append(plans, plan)
	}
	refused := submitPromotePlans(o, tr, plans)
	for _, p := range plans {
		if err := refused[p.d.ID]; err != nil {
			failed = append(failed, gin.H{"id": p.d.ID, httpshared.ErrorField: err.Error()})
			continue
		}
		promoted = append(promoted, *p.d)
	}
	return promoted, failed
}

func DownloadsPromotePreview(d PromoteDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		if d.SharedDir == "" {
			httpshared.RespondErrorMessage(c, http.StatusConflict, httpshared.ErrSharedDirNotConfig)
			return
		}
		var req promoteReq
		if err := c.ShouldBindJSON(&req); err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		if len(req.IDs) == 0 {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "empty ids")
			return
		}
		base, err := httpshared.ResolveTargetBase(req.TargetBase, d.SharedDir, d.Dests)
		if err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		userID, _, _ := auth.UserIDFromCtx(c)
		hidden, ok := d.hidden(c, userID)
		if !ok {
			return
		}
		previews := buildDownloadPreviews(&previewDeps{ctx: c.Request.Context(), hidden: hidden, store: d.Store, aiClient: d.AIClient, tmdbClient: d.TMDBClient, userID: userID, base: base}, req.IDs)
		c.JSON(http.StatusOK, gin.H{"previews": previews})
	}
}

func buildDownloadPreviews(d *previewDeps, ids []int) []gin.H {
	previews := make([]gin.H, 0, len(ids))
	for _, id := range ids {
		previews = append(previews, previewOneDownload(d, id))
	}
	return previews
}

func previewOneDownload(d *previewDeps, id int) gin.H {
	dl, err := d.store.Get(d.readCtx(), d.userID, id)
	if err != nil || dl == nil || d.hidden.hides(*dl) {
		return gin.H{"id": id, httpshared.ErrorField: errDownloadNotFound}
	}
	if dl.FilePath == "" {
		return gin.H{"id": id, httpshared.ErrorField: "file_path empty"}
	}
	if d.hidden.hidesBelow(dl.FilePath) {
		return gin.H{"id": id, httpshared.ErrorField: errPromoteNotWhole.Error()}
	}
	rawName := filepath.Base(dl.FilePath)
	if rawName == "" || rawName == "." || rawName == "/" {
		rawName = dl.Name
	}
	preview, err := renamer.GeneratePreview(d.ctx, d.aiClient, d.tmdbClient, rawName)
	if err != nil {
		return gin.H{"id": id, httpshared.ErrorField: err.Error()}
	}
	nonConflicting := renamer.ResolveTargetConflict(d.base, preview.TargetPath)
	return gin.H{
		"id":           id,
		"originalName": rawName,
		"cleanName":    preview.CleanName,
		"targetPath":   nonConflicting,
		"kind":         preview.Kind,
		"year":         preview.Year,
		"season":       preview.Season,
		"episode":      preview.Episode,
		"episodeName":  preview.EpisodeName,
	}
}

// DownloadsPromoteBrowse handles GET /api/downloads/promote/browse?path=movies&base=/mnt/gdrive/media
// — lists subfolders under {base}/path to feed the UI browser. Empty
// base = sharedDir. Does not expose files (dirs only).
func DownloadsPromoteBrowse(sharedDir string, dests []httpshared.PromoteDest) gin.HandlerFunc {
	return func(c *gin.Context) {
		if sharedDir == "" {
			httpshared.RespondErrorMessage(c, http.StatusConflict, httpshared.ErrSharedDirNotConfig)
			return
		}
		root, err := httpshared.ResolveTargetBase(c.Query("base"), sharedDir, dests)
		if err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		sub, err := httpshared.SanitizeSubdir(c.Query("path"))
		if err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		dir := joinIfSub(root, sub)
		if err := httpshared.CheckTarget(dir); err != nil {
			httpshared.RespondError(c, httpshared.TargetStatus(err, http.StatusForbidden), err)
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			c.JSON(http.StatusOK, gin.H{"dirs": []string{}, "path": sub})
			return
		}
		c.JSON(http.StatusOK, gin.H{"dirs": httpshared.ListDirs(httpshared.WithoutPrivate(dir, entries)), "path": sub})
	}
}

func joinIfSub(root, sub string) string {
	if sub == "" {
		return root
	}
	return filepath.Join(root, sub)
}

type previewDeps struct {
	ctx        context.Context
	hidden     hiddenDownloadFilter
	store      *downloads.Store
	aiClient   *ai.Client
	tmdbClient *tmdb.Client
	userID     int
	base       string
}

type promoteOpts struct {
	// allowed asks again whether userID may still promote when a queued copy
	// starts; nil allows everything (authentication off).
	allowed func(ctx context.Context, userID int) (bool, error)
	hidden  hiddenDownloadFilter
	// hiddenNow and revealed: see PromoteDeps.HiddenNow.
	hiddenNow func(ctx context.Context, userID int) (hiddenDownloadFilter, error)
	revealed  bool
	// reqCtx is the request ctx, used ONLY for the synchronous validation reads
	// (a dead client may abort those). The follow-ups that run after the file is
	// moved (SetFilePath, StopSeed) have a ctx of their own and never inherit it. Nil
	// (tests, boot reconcile) falls back to Background.
	reqCtx       context.Context
	store        *downloads.Store
	s            *streamer.Streamer
	aiClient     *ai.Client
	tmdbClient   *tmdb.Client
	sharedDir    string
	userID       int
	id           int
	targetSubdir string
	keepSeeding  bool
	renameIA     bool
	tracker      *transfer.Tracker // reports the move to the global Transfers dock (nil-safe)
	pending      *transfer.Store   // persists the copy intent so a restart can resume it (nil-safe)
	concMode     string            // "" / "auto" / "serial" / "parallel" — see TransferConcurrencyMode
}

// Transfer concurrency modes (config TransferConcurrencyMode).
const (
	transferModeAuto     = "auto"
	transferModeSerial   = "serial"
	transferModeParallel = "parallel"
)

// transferMode reads the transfer concurrency mode from the LIVE config (nil-safe → "").
func transferMode(cfg *config.Config) string {
	if cfg == nil {
		return ""
	}
	return cfg.StreamSnapshot().TransferConcurrencyMode
}

// shouldSerialize decides, based on mode + destination disk, whether copies run
// one at a time. "auto" (default) detects HDD; "serial"/"parallel" force it.
func shouldSerialize(mode, dst string) bool {
	switch mode {
	case transferModeSerial:
		return true
	case transferModeParallel:
		return false
	default: // "" ou "auto"
		return diskutil.IsRotational(dst)
	}
}

// promotePayload is the kind-specific JSON stored with a pending promote, so the
// boot reconciler can finish the copy AND re-point the download row + re-seed.
type promotePayload struct {
	SourceID    string `json:"sourceID,omitempty"`
	DownloadID  int    `json:"downloadID"`
	UserID      int    `json:"userID"`
	KeepSeeding bool   `json:"keepSeeding"`
	// Queued: the copy has created nothing at the destination, so the entry
	// does not own whatever is there. Absent in entries written before this
	// field, which are read as started.
	Queued bool `json:"queued,omitempty"`
	// Staged: this version wrote the entry, whose copy gets its name at the
	// destination only once complete; Published: it was about to (ownsDestination).
	Staged    bool `json:"staged,omitempty"`
	Published bool `json:"published,omitempty"`
	// Refused: a resume found other content at the destination (settleResumed).
	Refused bool `json:"refused,omitempty"`
	// Revealed: the request had hidden items revealed, so it may move them.
	Revealed bool `json:"revealed,omitempty"`
	// Base is the destination root, which no link may lead out of. Absent in
	// entries written before this field (TransferResume.baseOf finds theirs).
	Base string `json:"base,omitempty"`
}

// promotePlan is a validated promote ready to copy. Validation is synchronous
// (fast); the copy (lh.MovePathJob) runs afterwards in the background — see runPromotePlan.
type promotePlan struct {
	d       *downloads.Download
	src     string
	dst     string
	srcInfo os.FileInfo
	files   int
	bytes   int64
	// pid is the persisted pending entry; resume marks a copy that may find
	// its own earlier artifact at dst.
	pid    int64
	resume bool
	// published: what is at dst is this move's own copy.
	published bool
	// unhold ends the hold on src taken before there was a job; nil for none.
	unhold func()
}

// promotePreparePlan validates and resolves the paths SYNCHRONOUSLY (no copy).
// Returns (plan, nil) when there is something to move; (nil, nil) when the file
// is already at the destination (no-op); (nil, err) on validation failure —
// reportable in the immediate response. Separating validation from the copy lets
// the handler reply right away and push the copy (slow for large files) to the
// transfer pool, avoiding the reverse proxy's 504 on a long synchronous copy.
func promotePreparePlan(o *promoteOpts) (plan *promotePlan, err error) {
	d, err := o.store.Get(o.readCtx(), o.userID, o.id)
	if err != nil || d == nil || o.hidden.hides(*d) {
		return nil, errPromoteNotFound
	}
	if d.Status != downloads.StatusCompleted {
		return nil, errors.New("only completed downloads can be promoted")
	}
	if d.KeepSeeding {
		return nil, errPromoteDriveSeed
	}
	if d.Linked {
		return nil, errPromoteLinked
	}
	if d.FilePath == "" {
		return nil, errors.New("file_path empty — nothing to promote")
	}
	if o.hidden.hidesBelow(d.FilePath) {
		return nil, errPromoteNotWhole
	}
	// Naming the destination may ask the AI, which takes its time.
	unhold := o.tracker.Hold(d.FilePath)
	defer func() { // a panic is recovered by the server: it must not hold on either
		if plan == nil {
			unhold()
		}
	}()
	if plan, err = o.planMove(d); plan != nil {
		plan.unhold = unhold
	}
	return plan, err
}

// planMove decides where d's data goes; nil when it is there already.
func (o *promoteOpts) planMove(d *downloads.Download) (*promotePlan, error) {
	targetDir, err := promoteTargetDir(o)
	if err != nil {
		return nil, err
	}
	src := d.FilePath
	baseName := safeBaseName(src, d.Name)
	dst := promoteDestPath(o, baseName, &targetDir)
	if src == dst {
		return nil, nil // already in place
	}
	if dst, err = lb.StaysInside(dst, o.sharedDir); err != nil {
		return nil, err
	}
	// Destination-collision policy: a FRESH promote must never clobber an
	// existing item (the move's rename overwrites it) and must never mistake an
	// unrelated same-size decoy for "already copied" — the copy helper would
	// then DELETE the source. Only a persisted pending intent for this exact
	// src→dst pair (addPendingPromote writes it BEFORE the copy starts) turns an
	// existing destination into a legitimate RESUME of that interrupted copy.
	// Mirrors LocalMoveEntry's documented refuse-to-clobber behavior.
	_, dstErr := os.Stat(dst)
	resume := dstErr == nil && hasPendingPromoteIntent(o.pending, src, dst)
	if dstErr == nil && !resume {
		return nil, fmt.Errorf("destination already exists: %s", dst)
	}
	srcInfo, statErr := os.Stat(src)
	if statErr != nil {
		return nil, errors.New("source file does not exist: " + statErr.Error())
	}
	if err := ensureTargetDir(filepath.Dir(dst)); err != nil {
		return nil, err
	}
	files, bytes := lh.CountTree(src)
	return &promotePlan{d: d, src: src, dst: dst, srcInfo: srcInfo, files: files, bytes: bytes, resume: resume}, nil
}

// runPromotePlan performs the copy + post-processing of a plan. Runs INSIDE the
// transfer job (background); job may be nil (reporting becomes a no-op).
// lh.MovePathJob handles both file AND directory (whole-torrent is a folder).
func runPromotePlan(o *promoteOpts, p *promotePlan, job *transfer.Job) error {
	if p.d != nil && p.d.KeepSeeding {
		return errPromoteDriveSeed // never move a Drive copy, even on a resumed plan
	}
	if p.d != nil && p.d.Linked {
		return errPromoteLinked
	}
	if job.Canceled() {
		return canceledWhileQueued(p)
	}
	if err := o.stillAllowed(); err != nil {
		return unlessCanceled(p, job, err)
	}
	release, err := o.claimDestination(p)
	if err != nil {
		return unlessCanceled(p, job, err)
	}
	defer release()
	if err := o.checkSource(p); err != nil {
		o.releaseDestination(p)
		return unlessCanceled(p, job, err)
	}
	o.recordPlacing(p, job)
	defer job.OnPlace(nil)
	if err := p.move(job); err != nil {
		o.releaseDestination(p)
		return err
	}
	ctx, cancel := httpshared.AfterMoveCtx()
	defer cancel()
	if err = o.store.SetPromotedPath(ctx, *p.d, p.dst); err != nil {
		// The entry stays, and the next start records it.
		err = fmt.Errorf("the files moved, but the download could not be updated; it is on the next start: %w", err)
	}
	if err == nil || !o.keepSeeding { // seeding again would look at the old place
		applySeedingAfterPromote(o, p.d)
	}
	return err
}

// move moves the files: a fresh one never replaces what reached the destination
// since it was claimed.
func (p *promotePlan) move(job *transfer.Job) error {
	run := lh.MoveNewPathJob
	if p.resume {
		run = lh.MovePathJob
	}
	err := run(p.src, p.dst, p.srcInfo, job, p.files, p.bytes)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, lh.ErrMoveSourceChanged):
		return errPromoteStale
	case errors.Is(err, lh.ErrMoveDestTaken):
		return fmt.Errorf("%w: %s", errPromoteDestTaken, p.dst)
	case errors.Is(err, lh.ErrMoveCanceled):
		return canceledWhileQueued(p)
	}
	return errors.New("move file: " + err.Error())
}

// submitPromotePlans copies the validated plans in the background. The strategy
// depends on the DESTINATION disk:
//   - HDD (rotational): ONE sequential job. Parallel copies on the same HDD make
//     the disk head seek between them (seek thrashing) and the aggregate
//     throughput plummets versus one copy at a time.
//   - SSD/NVMe: ONE job per item → the pool runs several in parallel, with
//     per-file progress and no seek penalty.
//
// In both cases the intent is persisted BEFORE copying (resume on boot) and
// removed on completion, and the request returns immediately (no 504). A plan
// whose intent cannot be saved does not start: its error is returned by download.
func submitPromotePlans(o *promoteOpts, tr *transfer.Tracker, plans []*promotePlan) map[int]error {
	defer unholdPlans(plans) // their jobs hold them now
	started, failed := recordPlans(o, plans)
	startPlans(o, tr, started)
	return failed
}

func unholdPlans(plans []*promotePlan) {
	for _, p := range plans {
		if p.unhold != nil {
			p.unhold()
		}
	}
}

func recordPlans(o *promoteOpts, plans []*promotePlan) (recorded []*promotePlan, failed map[int]error) {
	failed = map[int]error{}
	for _, p := range plans {
		if err := addPendingPromote(o, p); err != nil {
			log.Printf("promote: #%d not started, its intent was not saved: %v", p.d.ID, err)
			failed[p.d.ID] = errPromoteNotRecorded
			continue
		}
		recorded = append(recorded, p)
	}
	return recorded, failed
}

func startPlans(o *promoteOpts, tr *transfer.Tracker, plans []*promotePlan) {
	if len(plans) == 0 {
		return
	}
	if shouldSerialize(o.concMode, plans[0].dst) {
		submitPromoteSerial(o, tr, plans)
		return
	}
	for _, p := range plans {
		p := p // capture per iteration
		tr.SubmitFor(o.userID, safeBaseName(p.src, p.d.Name), "promote", p.files, p.bytes, func(job *transfer.Job) {
			err := runPromotePlan(o, p, job)
			o.dropSettled(p.pid, err)
			if err != nil {
				job.Fail(err)
				log.Printf("promote: #%d %q failed: %v", p.d.ID, httpshared.SanitizeForLog(p.d.Name), err)
				return
			}
			job.Done()
		}, p.src, p.dst)
	}
}

// submitPromoteSerial copies all the plans in a single job, one at a time —
// used when the destination is an HDD (avoids seek thrashing from parallel copies).
func submitPromoteSerial(o *promoteOpts, tr *transfer.Tracker, plans []*promotePlan) {
	files, bytes := 0, int64(0)
	var paths []string
	for _, p := range plans {
		paths = append(paths, p.src, p.dst)
		files += p.files
		bytes += p.bytes
	}
	label := safeBaseName(plans[0].src, plans[0].d.Name)
	if len(plans) > 1 {
		label = fmt.Sprintf("%d items", len(plans))
	}
	tr.SubmitFor(o.userID, label, "promote", files, bytes, func(job *transfer.Job) {
		var firstErr error
		for _, p := range plans {
			err := runPromotePlan(o, p, job)
			o.dropSettled(p.pid, err)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				log.Printf("promote: #%d %q failed: %v", p.d.ID, httpshared.SanitizeForLog(p.d.Name), err)
			}
		}
		if firstErr != nil {
			job.Fail(firstErr)
			return
		}
		job.Done()
	}, paths...)
}

// addPendingPromote persists a promotion's intent (resume on boot) and
// keeps the id used to remove it on completion.
func addPendingPromote(o *promoteOpts, p *promotePlan) (err error) {
	p.published = p.resume // canceled before it runs, the entry still has to say so
	p.pid, err = o.pending.Add(pendingCtx(), transfer.Pending{Kind: "promote", Src: p.src, Dst: p.dst, Payload: o.payload(p, !p.resume)})
	return err
}

func promoteTargetDir(o *promoteOpts) (string, error) {
	subdir, err := httpshared.SanitizeSubdir(o.targetSubdir)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(o.sharedDir, subdir)
	return dir, httpshared.CheckTarget(dir)
}

func safeBaseName(src, fallbackName string) string {
	baseName := filepath.Base(src)
	if baseName == "" || baseName == "." || baseName == "/" {
		return fallbackName
	}
	return baseName
}

func promoteDestPath(o *promoteOpts, baseName string, targetDir *string) string {
	if o.renameIA && o.aiClient != nil {
		preview, err := renamer.GeneratePreview(context.Background(), o.aiClient, o.tmdbClient, baseName)
		if err == nil && preview != nil {
			targetRel := renamer.ResolveTargetConflict(o.sharedDir, preview.TargetPath)
			dst := filepath.Join(o.sharedDir, targetRel)
			*targetDir = filepath.Dir(dst)
			return dst
		}
	}
	return filepath.Join(*targetDir, baseName)
}

// hasPendingPromoteIntent reports whether a persisted transfer intent of kind
// "promote" whose copy has started covers the src→dst pair — i.e. an existing
// destination is (the partial or complete artifact of) THAT interrupted copy, so
// proceeding is a resume rather than a clobber. A refused entry does not own
// what is at the destination. A nil or unreadable pending store means no
// intent: the fresh-move collision rule applies.
func hasPendingPromoteIntent(pending *transfer.Store, src, dst string) bool {
	list, err := pending.List(pendingCtx())
	if err != nil {
		return false
	}
	for _, p := range list {
		if p.Kind != "promote" || p.Src != src || p.Dst != dst {
			continue
		}
		pl := decodePromote(p)
		if owns, err := pl.ownsDestination(src, dst); err == nil && owns && !pl.Refused {
			return true
		}
	}
	return false
}

func ensureTargetDir(targetDir string) error {
	// #nosec G301 -- media/cache dir; 0755 intentional so the media server can read it
	return os.MkdirAll(targetDir, 0755)
}

// seededByOthers reports whether another user seeds d's torrent. A failed read
// says yes: stopping someone else's seed is the worse mistake. A finished row
// alone is no seed: public torrents are dropped when they complete.
func seededByOthers(o *promoteOpts, d *downloads.Download, h metainfo.Hash) bool {
	seeds := o.s.IsSeedPinned(h) || o.s.MatchesSeedTrackerCached(h)
	if o.store == nil || !seeds {
		return false
	}
	other, err := o.store.OtherUserSeeds(pendingCtx(), d.InfoHash, d.UserID)
	if err != nil {
		log.Printf("promote: #%d: seed kept, other rows unknown: %v", d.ID, err)
		return true
	}
	return other
}

// applySeedingAfterPromote re-points or stops the torrent after its file was
// moved to the promote destination. keepSeeding=false → Drop (stop seeding).
// keepSeeding=true → Drop + re-add so anacrolix picks up the relocatedStorage at
// the NEW path and keeps seeding IMMEDIATELY. Without the re-add the live torrent
// kept pointing at the old (now-moved) file and silently stopped serving until
// the next boot auto-seed — "keepSeeding" didn't actually keep it sending.
// Mirrors the downloads worker's reseedAfterCompletion.
func applySeedingAfterPromote(o *promoteOpts, d *downloads.Download) {
	if d.InfoHash == "" {
		return
	}
	var h metainfo.Hash
	if err := h.FromHexString(d.InfoHash); err != nil {
		return
	}
	if !o.keepSeeding {
		// User promoted WITHOUT "keep seeding" → stop for good, clear the
		// persisted auto-seed and mark the completed row as seed-stopped so the
		// next boot does not reactivate the torrent. Best-effort: the promote
		// outcome does not depend on the seed teardown.
		var stopErr error
		if d.Status == downloads.StatusCompleted {
			stopErr = o.store.StopSeed(pendingCtx(), d.UserID, d.ID)
		}
		if !seededByOthers(o, d, h) {
			_ = o.s.DropSeed(h)
			return
		}
		if stopErr != nil {
			// Reopening now would seed the promoted file too: its row still says so.
			log.Printf("promote: #%d: torrent not reopened, its seed could not be stopped: %v", d.ID, stopErr)
			return
		}
		// Someone else still seeds it: only reopen it below, so it
		// stops reading the file at its old place.
	}
	o.s.Drop(h)
	// file_path was just updated to the new destination, so EnsureActive's
	// relocatedStorage resolves the moved file and seeds it in place (no re-download).
	// SeedSource prefers a bare info_hash magnet → the cached metainfo resolves it
	// without re-fetching the (often dead) origin .torrent URL.
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if _, err := o.s.EnsureActive(ctx, d.SeedSource()); err != nil {
		log.Printf("promote: reseed #%d %q from new location failed: %v", d.ID, httpshared.SanitizeForLog(d.Name), err)
	}
}

// DownloadsPromoteDests handles GET /api/promote/destinations — returns the
// list of available promote destinations (name + path). The first is always
// "Biblioteca" (sharedDir), followed by the ones configured in promote_dirs.
func DownloadsPromoteDests(sharedDir string, dests []httpshared.PromoteDest) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, BuildPromoteDests(sharedDir, dests))
	}
}

// DownloadsStopSeed handles POST /api/downloads/:id/stop-seed — "Stop" in the UI.
// Stops seeding AND removes the row from the downloads list (the files stay on
// disk): the user expects the torrent to vanish from the downloads area, not to
// merely migrate from "Seeding" to "On disk". DropSeed clears the persisted
// auto-seed so the next boot does not resurrect the torrent.
func DownloadsStopSeed(store *downloads.Store, s *streamer.Streamer, worker DownloadRemover) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrInvalidID)
			return
		}
		// One detached block: Get → delete row → stop the seed (persisted, irreversible).
		wctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		userID, isAdmin, _ := auth.UserIDFromCtx(c)
		d, err := store.Get(wctx, userID, id)
		if err != nil || d == nil {
			httpshared.RespondErrorMessage(c, http.StatusNotFound, errDownloadNotFound)
			return
		}
		// Any status (completed, paused, …): the row leaves the list. The old
		// status='completed' guard made the pause→stop flow have no effect at all
		// on the listing.
		row, err := store.DeleteScoped(wctx, userID, id, isAdmin)
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		if row != nil {
			log.Printf("downloads: stopSeed user=%d id=%d infoHash=%s name=%q admin=%v", userID, row.ID, httpshared.SanitizeForLog(row.InfoHash), httpshared.SanitizeForLog(row.Name), isAdmin)
		}
		stopSeedOf(wctx, store, s, worker, row)
		c.Status(http.StatusNoContent)
	}
}

// pendingCtx returns a bounded context for the pending-transfer bookkeeping.
// The intent row is the crash-recovery marker of a copy that outlives its
// request (and its completion runs on a transfer goroutine), so these writes
// are deliberately not tied to any request. The cancel is released by the
// timeout.
func pendingCtx() context.Context {
	ctx, cancel := httpshared.DetachedCtx(context.Background())
	_ = cancel // bounded by DetachedWriteTimeout; no request to release on
	return ctx
}

// readCtx is the promote's validation-read ctx (the request's, else Background).
func (o *promoteOpts) readCtx() context.Context {
	if o == nil || o.reqCtx == nil {
		return context.Background()
	}
	return o.reqCtx
}

// readCtx is the preview's request ctx (Background when a caller built the deps
// without one).
func (d *previewDeps) readCtx() context.Context {
	if d == nil || d.ctx == nil {
		return context.Background()
	}
	return d.ctx
}
