package handlers

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/ai"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/imagesearch"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/tmdb"
)

// artNegativeTTL bounds how long a "no art found" marker suppresses re-running
// the resolve chain. Two days: long enough to spare repeated AI+TMDB+web calls
// for a title with no art, short enough that a home/library visit (batch
// resolve) picks up art added to TMDB later without waiting on a play.
const artNegativeTTL = 48 * time.Hour

// StreamArt handles GET /api/stream/art/:hash — serves the persisted thumbnail
// for a torrent. This path is intentionally CHEAP (a single DB read + either a
// redirect or a disk read): it's hit once per card across long lists, so it must
// never block on the swarm, ffmpeg, or the network. Resolution of *new* art
// (which can be slow) happens out-of-band in ResolveArt, triggered on play.
//
//	302 → TMDB poster (source=tmdb; browser loads from the CDN)
//	200 → JPEG bytes (source=torrent/frame, served from the .art cache)
//	204 → no art resolved yet (frontend falls back to title-based TMDB)
func StreamArt(s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		h, err := parseHash(c.Param("hash"))
		if err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		cache := s.MetadataCache()
		if cache == nil {
			c.Status(http.StatusNoContent)
			return
		}
		art := cache.GetArt(c.Request.Context(), h.HexString())
		if art == nil {
			respondNoArt(c)
			return
		}
		if art.Source == "tmdb" && art.PosterURL != "" {
			// 302 keeps the heavy image bytes off our server and lets the browser
			// cache them against the CDN URL.
			c.Redirect(http.StatusFound, art.PosterURL)
			return
		}
		if art.Path != "" {
			data, rerr := s.ReadArtBytes(art.Path)
			if rerr != nil || len(data) == 0 {
				c.Status(http.StatusNoContent)
				return
			}
			c.Header(httpshared.CacheControl, httpshared.CachePublicDay)
			c.Data(http.StatusOK, httpshared.MIMEJPEG, data)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

// frameCaptureSeconds are the timestamps (in priority order) we try when
// grabbing a representative frame — past the typical intro/black first, then
// progressively earlier for short clips.
var frameCaptureSeconds = []int{120, 60, 30, 5}

// artResponder abstracts gin's JSON/Status writers so the same resolve chain
// serves both the single-hash handler and the batch handler.
type artResponder interface {
	JSON(code int, obj any)
	Status(code int)
}

type artResolveCtx struct {
	resp         artResponder
	s            *streamer.Streamer
	cache        *streamer.MetadataCache
	tmdbClient   *tmdb.Client
	h            metainfo.Hash
	hash         string
	existingRank int
	ctx          context.Context
	existing     *streamer.CachedArt
	webSearch    *imagesearch.Chain
	isAudio      bool
	rawName      string
	nameOverride string
	aiClient     *ai.Client
	query        string
	frameJobs    *sync.Map
	fileIdx      int
}

// ResolveArt handles POST /api/stream/art/:hash/resolve?file=N — runs the art
// resolution chain and persists the best result keyed by info_hash, so it's
// never recomputed. Triggered by the player on play. Idempotent: if a result of
// equal-or-higher rank is already persisted it returns immediately without
// touching the swarm, TMDB, or ffmpeg.
//
// Chain (highest trust first): embedded torrent image → TMDB poster (by cached
// name) → captured video frame.
func ResolveArt(s *streamer.Streamer, tmdbClient *tmdb.Client, aiClient *ai.Client, webSearch *imagesearch.Chain) gin.HandlerFunc {
	var frameJobs sync.Map
	return func(c *gin.Context) {
		resolveArtHandler(c, s, tmdbClient, aiClient, webSearch, &frameJobs)
	}
}

func resolveArtHandler(c *gin.Context, s *streamer.Streamer, tmdbClient *tmdb.Client, aiClient *ai.Client, webSearch *imagesearch.Chain, frameJobs *sync.Map) {
	h, err := parseHash(c.Param("hash"))
	if err != nil {
		httpshared.RespondError(c, http.StatusBadRequest, err)
		return
	}
	cache := s.MetadataCache()
	if cache == nil {
		httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, "metadata cache disabled")
		return
	}
	fileIdx, _ := strconv.Atoi(c.DefaultQuery("file", "-1"))
	env := &artResolver{s: s, cache: cache, tmdbClient: tmdbClient, aiClient: aiClient, webSearch: webSearch, frameJobs: frameJobs}
	runArtResolve(c.Request.Context(), c, env, h, fileIdx, c.Query("name"))
}

type artBatchItem struct {
	Hash string `json:"hash"`
	Name string `json:"name"`
	File int    `json:"file"`
}

// artResolver bundles the shared deps for single + batch art resolve (keeps
// function arity under Sonar S107).
type artResolver struct {
	s          *streamer.Streamer
	cache      *streamer.MetadataCache
	tmdbClient *tmdb.Client
	aiClient   *ai.Client
	webSearch  *imagesearch.Chain
	frameJobs  *sync.Map
}

// ResolveArtBatch handles POST /api/stream/art/resolve/batch {items:[{hash,name?,file?}]}
// → {results:{hash:{source,...}}} — runs the art chain for MANY library tiles in ONE
// call instead of one POST /stream/art/:hash/resolve per card on 204 (Perf #6).
func ResolveArtBatch(s *streamer.Streamer, tmdbClient *tmdb.Client, aiClient *ai.Client, webSearch *imagesearch.Chain) gin.HandlerFunc {
	var frameJobs sync.Map
	return func(c *gin.Context) {
		var req struct {
			Items []artBatchItem `json:"items"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || len(req.Items) == 0 {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "items is required")
			return
		}
		if len(req.Items) > 50 {
			httpshared.RespondErrorMessage(c, http.StatusRequestEntityTooLarge, "too many items")
			return
		}
		cache := s.MetadataCache()
		if cache == nil {
			httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, "metadata cache disabled")
			return
		}
		c.JSON(http.StatusOK, gin.H{"results": resolveArtBatchConcurrent(
			c.Request.Context(), &artResolver{s: s, cache: cache, tmdbClient: tmdbClient, aiClient: aiClient, webSearch: webSearch, frameJobs: &frameJobs},
			heldOnly(c, req.Items, func(i artBatchItem) string { return i.Hash }),
		)})
	}
}

func resolveArtBatchConcurrent(rctx context.Context, env *artResolver, items []artBatchItem) map[string]gin.H {
	results := make(map[string]gin.H, len(items))
	var mu sync.Mutex
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for _, item := range items {
		h, err := parseHash(item.Hash)
		if err != nil {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(hashKey string, name string, fileIdx int, h metainfo.Hash) {
			defer wg.Done()
			defer func() { <-sem }()
			out := resolveArtBatchOne(rctx, env, h, fileIdx, name)
			mu.Lock()
			results[hashKey] = out
			mu.Unlock()
		}(item.Hash, item.Name, item.File, h)
	}
	wg.Wait()
	return results
}

func resolveArtBatchOne(rctx context.Context, env *artResolver, h metainfo.Hash, fileIdx int, name string) gin.H {
	var cap artCaptureResponder
	runArtResolve(rctx, &cap, env, h, fileIdx, name)
	if cap.Code == http.StatusNoContent {
		return gin.H{"resolved": false}
	}
	if cap.Body != nil {
		return cap.Body
	}
	return gin.H{"resolved": false}
}

// respondNoArt answers "no art": 204, or a bodiless 499 when the read that found
// nothing was really a cancelled one (the client is gone).
func respondNoArt(c *gin.Context) {
	if httpshared.AbortIfClientGone(c, c.Request.Context().Err()) {
		return
	}
	c.Status(http.StatusNoContent)
}

// artCaptureResponder records the last JSON/Status written by the resolve chain.
type artCaptureResponder struct {
	Code int
	Body gin.H
}

func (w *artCaptureResponder) JSON(code int, obj any) {
	w.Code = code
	if m, ok := obj.(gin.H); ok {
		w.Body = m
		return
	}
	if m, ok := obj.(map[string]any); ok {
		w.Body = gin.H(m)
		return
	}
	w.Body = gin.H{"source": obj}
}

func (w *artCaptureResponder) Status(code int) { w.Code = code }

func runArtResolve(
	rctx context.Context,
	resp artResponder,
	env *artResolver,
	h metainfo.Hash,
	fileIdx int,
	nameOverride string,
) {
	hash := h.HexString()
	existing := env.cache.GetArt(rctx, hash)
	if rctx.Err() != nil {
		// The read above may have been cut short: do not mistake that for "no art
		// yet" and run a chain whose results would be persisted over the real one.
		resp.Status(http.StatusNoContent)
		return
	}
	existingRank := 0
	if existing != nil {
		existingRank = streamer.ArtSourceRank(existing.Source)
	}
	if existingRank >= streamer.ArtSourceRank("torrent") {
		resp.JSON(http.StatusOK, gin.H{"source": existing.Source, "reused": true})
		return
	}
	if env.cache.ArtNegativeFresh(rctx, hash, artNegativeTTL) {
		resp.Status(http.StatusNoContent)
		return
	}

	ctx, cancel := context.WithTimeout(rctx, 25*time.Second)
	defer cancel()

	a := &artResolveCtx{
		resp:         resp,
		s:            env.s,
		cache:        env.cache,
		tmdbClient:   env.tmdbClient,
		h:            h,
		hash:         hash,
		existing:     existing,
		existingRank: existingRank,
		ctx:          ctx,
		aiClient:     env.aiClient,
		webSearch:    env.webSearch,
		frameJobs:    env.frameJobs,
		fileIdx:      fileIdx,
		nameOverride: nameOverride,
	}
	buildArtQuery(a)

	if resolveTorrentArt(a) {
		return
	}
	if resolveTMDBArt(a) {
		return
	}
	if resolveWebArt(a) {
		return
	}
	if resolveFrameCapture(a) {
		return
	}

	// A deadline/cancel hit means the chain was cut short (slow swarm read
	// starving TMDB/web, client gone) — the miss is not a real answer, so
	// don't persist the negative marker or the next resolve can't retry.
	if ctx.Err() != nil || rctx.Err() != nil {
		resp.Status(http.StatusNoContent)
		return
	}
	persistArt(ctx, env.cache, hash, &streamer.CachedArt{Source: streamer.ArtSourceNone})
	resp.Status(http.StatusNoContent)
}

func buildArtQuery(a *artResolveCtx) {
	if meta := a.cache.Get(a.ctx, a.hash); meta != nil {
		a.rawName = meta.Name
		a.isAudio = isAudioOnlyMeta(meta)
	}
	if a.rawName == "" {
		a.rawName = a.nameOverride
	}
	a.query = a.rawName
	if a.aiClient != nil && a.rawName != "" {
		a.query = queryAIIdentify(a.ctx, a.aiClient, a.rawName)
	}
}

func isAudioOnlyMeta(meta *streamer.CachedMeta) bool {
	if len(meta.Files) == 0 {
		return false
	}
	for _, f := range meta.Files {
		if f.IsVideo {
			return false
		}
	}
	return true
}

func queryAIIdentify(ctx context.Context, aiClient *ai.Client, rawName string) string {
	res, _, aerr := aiClient.IdentifyTitle(ctx, rawName)
	if aerr == nil && res.Query() != "" {
		return res.Query()
	}
	return rawName
}

func resolveTorrentArt(a *artResolveCtx) bool {
	if a.existingRank >= streamer.ArtSourceRank("torrent") {
		return false
	}
	data, _, terr := a.s.TorrentImage(a.ctx, a.h)
	if terr != nil || len(data) == 0 {
		return false
	}
	rel, serr := a.s.SaveArtBytes(a.h, data)
	if serr != nil {
		return false
	}
	art := &streamer.CachedArt{Source: "torrent", Path: rel}
	if a.existing != nil {
		art.TmdbID, art.ImdbID = a.existing.TmdbID, a.existing.ImdbID
	}
	persistArt(a.ctx, a.cache, a.hash, art)
	a.resp.JSON(http.StatusOK, gin.H{"source": "torrent"})
	return true
}

func resolveTMDBArt(a *artResolveCtx) bool {
	if a.existingRank >= streamer.ArtSourceRank("tmdb") || a.tmdbClient == nil || a.query == "" {
		return false
	}
	m, merr := a.tmdbClient.Match(a.ctx, a.query)
	if merr != nil || m == nil || m.PosterURL == "" {
		return false
	}
	persistArt(a.ctx, a.cache, a.hash, &streamer.CachedArt{
		Source:    "tmdb",
		PosterURL: m.PosterURL,
		TmdbID:    m.TmdbID,
		ImdbID:    m.ImdbID,
	})
	a.resp.JSON(http.StatusOK, gin.H{"source": "tmdb", "tmdbId": m.TmdbID, "imdbId": m.ImdbID})
	return true
}

func resolveWebArt(a *artResolveCtx) bool {
	if a.existingRank >= streamer.ArtSourceRank("web") || a.webSearch == nil {
		return false
	}
	webQuery := a.query
	if a.isAudio && a.aiClient != nil && a.rawName != "" {
		if mq := a.aiClient.MusicQuery(a.ctx, a.rawName); mq != "" {
			webQuery = mq
		}
	}
	if webQuery == "" {
		return false
	}
	data, _, src, werr := a.webSearch.Find(a.ctx, webQuery)
	if werr != nil || len(data) == 0 {
		return false
	}
	rel, serr := a.s.SaveArtBytes(a.h, data)
	if serr != nil {
		return false
	}
	persistArt(a.ctx, a.cache, a.hash, &streamer.CachedArt{Source: "web", Path: rel})
	a.resp.JSON(http.StatusOK, gin.H{"source": "web", "via": src})
	return true
}

func resolveFrameCapture(a *artResolveCtx) bool {
	if a.fileIdx < 0 || a.existingRank >= streamer.ArtSourceRank("frame") {
		return false
	}
	if _, busy := a.frameJobs.LoadOrStore(a.hash, true); busy {
		a.resp.JSON(http.StatusAccepted, gin.H{"source": "frame", "status": "processing"})
		return true
	}
	go func() {
		defer a.frameJobs.Delete(a.hash)
		bg, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, at := range frameCaptureSeconds {
			data, _, ferr := a.s.ExtractThumbnail(bg, a.h, a.fileIdx, at)
			if ferr != nil {
				return
			}
			if len(data) == 0 {
				continue
			}
			if rel, serr := a.s.SaveArtBytes(a.h, data); serr == nil {
				persistArt(context.Background(), a.cache, a.hash, &streamer.CachedArt{Source: "frame", Path: rel})
			}
			return
		}
	}()
	a.resp.JSON(http.StatusAccepted, gin.H{"source": "frame", "status": "processing"})
	return true
}

// persistArt saves a resolved thumbnail on a ctx detached from the resolve
// chain's own deadline and from the request: a step that already produced (and,
// for byte-backed art, wrote) the image must not lose its row because the 25s
// budget or the client ran out an instant later.
func persistArt(parent context.Context, cache *streamer.MetadataCache, hash string, art *streamer.CachedArt) {
	ctx, cancel := httpshared.DetachedCtx(parent)
	defer cancel()
	_ = cache.SetArt(ctx, hash, art)
}
