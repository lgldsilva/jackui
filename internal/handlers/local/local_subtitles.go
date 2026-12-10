package local

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/localcache"
	"github.com/lgldsilva/jackui/internal/parser"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/subtitles"
)

const errMissingMountOrPath = "missing mount or path"

// Local file probe/sidecar/auto endpoints — mirror /api/stream/{probe,sidecars,
// sidecar,subtrack} + /api/subtitles/auto, but keyed by mount+path instead of
// torrent hash+file index. The frontend's MediaSource union dispatches to
// these when source.kind === "local".

// localSubtitleExtensions matches the streamer's subtitleExtensions but is
// duplicated here because the streamer's map is unexported and we don't want
// a cross-package dep for 5 lines.
var localSubtitleExtensions = map[string]string{
	".srt": "srt",
	".vtt": "vtt",
	".ass": "ass",
	".ssa": "ssa",
	".sub": "sub",
}

// localProbeCache caches ffprobe results per absolute path + mtime, so opening
// the same file twice in a session doesn't re-probe.
type localProbeKey struct {
	path  string
	mtime int64
}

var (
	localProbeCacheMu sync.RWMutex
	localProbeCache   = make(map[localProbeKey]streamer.ProbeResult)
)

func LocalProbe(b *lb.Browser) gin.HandlerFunc {
	return func(c *gin.Context) {
		mount := c.Query("mount")
		path := c.Query("path")
		if mount == "" || path == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, errMissingMountOrPath)
			return
		}
		if !CheckMountAccess(b, c, mount) {
			return
		}
		if b.MountEncrypted(mount) {
			localProbeEncrypted(c, b, mount, path)
			return
		}
		abs, st, ok := resolveLocalProbeFile(c, b, mount, path)
		if !ok {
			return
		}
		serveCachedProbe(c, localProbeKey{abs, st.ModTime().UnixNano()}, abs)
	}
}

// serveCachedProbe answers from the probe cache, or probes src and caches it.
func serveCachedProbe(c *gin.Context, key localProbeKey, src string) {
	localProbeCacheMu.RLock()
	v, ok := localProbeCache[key]
	localProbeCacheMu.RUnlock()
	if ok {
		c.JSON(http.StatusOK, v)
		return
	}
	result, ok := runLocalFFProbe(c, src)
	if !ok {
		return
	}
	localProbeCacheMu.Lock()
	if len(localProbeCache) >= 2000 {
		localProbeCache = make(map[localProbeKey]streamer.ProbeResult)
	}
	localProbeCache[key] = result
	localProbeCacheMu.Unlock()
	c.JSON(http.StatusOK, result)
}

func resolveLocalProbeFile(c *gin.Context, b *lb.Browser, mount, path string) (string, os.FileInfo, bool) {
	abs, err := b.ResolvePath(mount, ScopePath(b, c, mount, path))
	if err != nil {
		httpshared.RespondError(c, http.StatusBadRequest, err)
		return "", nil, false
	}
	st, err := os.Stat(abs)
	if err != nil {
		httpshared.RespondErrorMessage(c, http.StatusNotFound, httpshared.ErrFileNotFound)
		return "", nil, false
	}
	return abs, st, true
}

func runLocalFFProbe(c *gin.Context, abs string) (streamer.ProbeResult, bool) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()
	// Unified probe: same ffprobe invocation + parser as the torrent path
	// (streamer.Probe), so /api/local/probe returns exactly the shape /stream/probe
	// does — no duplicate decoder to drift.
	result, err := streamer.ProbeLocal(ctx, abs)
	if err != nil {
		httpshared.RespondError(c, http.StatusBadGateway, err)
		return streamer.ProbeResult{}, false
	}
	return result, true
}

type localSidecarSub struct {
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Language string `json:"language"`
	Format   string `json:"format"`
	Match    int    `json:"match"` // 2=basename match, 1=in same dir, 0=other
}

func collectDirSubs(dir, baseNoExt string) ([]localSidecarSub, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	cands := make([]sidecarCandidate, 0, len(entries))
	for _, e := range entries {
		var size int64
		if info, _ := e.Info(); info != nil {
			size = info.Size()
		}
		cands = append(cands, sidecarCandidate{name: e.Name(), size: size, isDir: e.IsDir()})
	}
	return rankSidecars(cands, baseNoExt), nil
}

// sidecarCandidate is one directory entry, from disk or from an encrypted
// mount's namespace (plaintext name and size).
type sidecarCandidate struct {
	name  string
	size  int64
	isDir bool
}

// rankSidecars keeps the subtitle files and ranks basename matches first.
func rankSidecars(cands []sidecarCandidate, baseNoExt string) []localSidecarSub {
	var subs []localSidecarSub
	for _, e := range cands {
		if e.isDir {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.name))
		format, ok := localSubtitleExtensions[ext]
		if !ok {
			continue
		}
		match := 1
		if strings.HasPrefix(strings.TrimSuffix(e.name, ext), baseNoExt) {
			match = 2
		}
		subs = append(subs, localSidecarSub{
			Name:     e.name,
			Size:     e.size,
			Language: detectLangFromName(e.name),
			Format:   format,
			Match:    match,
		})
	}
	sort.SliceStable(subs, func(i, j int) bool {
		return subs[i].Match > subs[j].Match
	})
	return subs
}

// LocalSidecars handles GET /api/local/sidecars?mount=&path=
// Lists .srt/.vtt/.ass/.ssa files in the same directory as the video that
// share its base filename (or "match" loosely — any sub in the dir, ranked by
// basename overlap).
func LocalSidecars(b *lb.Browser) gin.HandlerFunc {
	return func(c *gin.Context) {
		mount := c.Query("mount")
		path := c.Query("path")
		if mount == "" || path == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, errMissingMountOrPath)
			return
		}
		if !CheckMountAccess(b, c, mount) {
			return
		}
		if b.MountEncrypted(mount) {
			localSidecarsEncrypted(c, b, mount, path)
			return
		}
		abs, err := b.ResolvePath(mount, ScopePath(b, c, mount, path))
		if err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		dir := filepath.Dir(abs)
		baseNoExt := strings.TrimSuffix(filepath.Base(abs), filepath.Ext(abs))

		subs, err := collectDirSubs(dir, baseNoExt)
		if err != nil {
			httpshared.RespondError(c, http.StatusBadGateway, err)
			return
		}
		if subs == nil {
			subs = []localSidecarSub{}
		}
		c.JSON(http.StatusOK, subs)
	}
}

// LocalSidecarRead handles GET /api/local/sidecar?mount=&path=&name=
// Reads one sidecar file from the video's directory and returns it as WebVTT.
// SRT is converted with the existing subtitles.SRTToVTT helper. ASS/SSA fall
// through as text/plain (same fallback as the torrent sidecar handler).
func LocalSidecarRead(b *lb.Browser) gin.HandlerFunc {
	return func(c *gin.Context) {
		mount := c.Query("mount")
		path := c.Query("path")
		name := c.Query("name")
		if mount == "" || path == "" || name == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "missing mount, path or name")
			return
		}
		if !CheckMountAccess(b, c, mount) {
			return
		}
		cleanName, err := sanitizeSidecarName(name)
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid name")
			return
		}
		ext := strings.ToLower(filepath.Ext(cleanName))
		format, ok := localSubtitleExtensions[ext]
		if !ok {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "unsupported subtitle format")
			return
		}
		raw, ok := readSidecarBytes(c, b, mount, path, cleanName)
		if !ok {
			return
		}
		writeSidecar(c, format, raw)
	}
}

// readSidecarBytes reads the sidecar next to the video: through the decrypted
// view on an encrypted mount (the plaintext name does not exist on disk), from
// disk otherwise. false means the error response was written.
func readSidecarBytes(c *gin.Context, b *lb.Browser, mount, path, name string) ([]byte, bool) {
	if b.MountEncrypted(mount) {
		return readSidecarEncrypted(c, b, mount, path, name)
	}
	abs, err := b.ResolvePath(mount, ScopePath(b, c, mount, path))
	if err != nil {
		httpshared.RespondError(c, http.StatusBadRequest, err)
		return nil, false
	}
	subPath := filepath.Join(filepath.Dir(abs), name)
	// #nosec G304 -- path validado por Browser.ResolvePath (guarda traversal/symlink) ou derivado de hash/config interna
	raw, err := os.ReadFile(subPath)
	if err != nil {
		httpshared.RespondError(c, http.StatusNotFound, err)
		return nil, false
	}
	return raw, true
}

// writeSidecar answers a sidecar as WebVTT (SRT converted) or plain text.
func writeSidecar(c *gin.Context, format string, raw []byte) {
	var body []byte
	switch format {
	case "srt":
		body = subtitles.SRTToVTT(raw)
	case "vtt":
		body = raw
	default:
		c.Header(httpshared.ContentType, "text/plain; charset=utf-8")
		c.Header(httpshared.CacheControl, httpshared.CacheImmutable)
		_, _ = c.Writer.Write(raw)
		return
	}
	c.Header(httpshared.ContentType, httpshared.MIMEVTT)
	c.Header(httpshared.CacheControl, httpshared.CacheImmutable)
	_, _ = c.Writer.Write(body)
}

// sanitizeSidecarName validates the sidecar name coming from the request: it must be a
// pure file name — no separators, no traversal tokens — so that the
// Join with the video's directory (already guarded by ResolvePath) never escapes the
// mount. Previously an exact ".." was only blocked indirectly by the extension
// whitelist; the invariant is now local and testable.
func sanitizeSidecarName(name string) (string, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) || filepath.Base(name) != name {
		return "", errors.New("invalid sidecar name")
	}
	return name, nil
}

func LocalSubtitlesAuto(b *lb.Browser, subClient *subtitles.Client) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		mount := ctx.Query("mount")
		path := ctx.Query("path")
		if mount == "" || path == "" {
			httpshared.RespondErrorMessage(ctx, http.StatusBadRequest, errMissingMountOrPath)
			return
		}
		if !CheckMountAccess(b, ctx, mount) {
			return
		}
		if b.MountEncrypted(mount) {
			localSubtitlesAutoEncrypted(ctx, b, subClient, mount, path)
			return
		}
		abs, f, st, ok := resolveLocalFileWithStat(ctx, b, mount, path)
		if !ok {
			return
		}
		defer f.Close()
		langs := ctx.DefaultQuery("langs", "pt-BR,pt")
		hashRes, query, hashErr := computeOSHash(f, st, abs)
		opts := buildSearchOpts(query, langs, hashRes, hashErr)
		// query is extension-stripped (for the search); the response's "file"
		// field should carry the real filename with extension.
		serveAutoSubtitles(ctx, subClient, filepath.Base(abs), opts, hashRes, hashErr)
	}
}

func resolveLocalFileWithStat(ctx *gin.Context, b *lb.Browser, mount, path string) (string, *os.File, os.FileInfo, bool) {
	abs, err := b.ResolvePath(mount, ScopePath(b, ctx, mount, path))
	if err != nil {
		httpshared.RespondError(ctx, http.StatusBadRequest, err)
		return "", nil, nil, false
	}
	// #nosec G304 -- path validado por Browser.ResolvePath (guarda traversal/symlink) ou derivado de hash/config interna
	f, err := os.Open(abs)
	if err != nil {
		httpshared.RespondError(ctx, http.StatusNotFound, err)
		return "", nil, nil, false
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		httpshared.RespondError(ctx, http.StatusInternalServerError, err)
		return "", nil, nil, false
	}
	return abs, f, st, true
}

func computeOSHash(f *os.File, st os.FileInfo, abs string) (streamer.HashResult, string, error) {
	var hashRes streamer.HashResult
	var hashErr error
	if st.Size() >= 64*1024 {
		hashRes, hashErr = streamer.ComputeFileOSHash(f, st.Size())
	} else {
		hashErr = errors.New("file too small for OS hash")
	}
	baseName := filepath.Base(abs)
	return hashRes, strings.TrimSuffix(baseName, filepath.Ext(baseName)), hashErr
}

func buildSearchOpts(query, langs string, hashRes streamer.HashResult, hashErr error) subtitles.SearchOpts {
	parsed := parser.Parse(query)
	opts := subtitles.SearchOpts{
		Query:     query,
		Languages: langs,
		Season:    parsed.Season,
		Episode:   parsed.Episode,
	}
	if hashErr == nil {
		opts.MovieHash = hashRes.Hash
		opts.MovieBytesize = hashRes.Size
	}
	return opts
}

func serveAutoSubtitles(ctx *gin.Context, subClient *subtitles.Client, baseName string, opts subtitles.SearchOpts, hashRes streamer.HashResult, hashErr error) {
	results, err := subClient.SearchAuto(opts)
	if err != nil {
		httpshared.RespondErrorFields(ctx, http.StatusBadGateway, err, gin.H{
			"osHash":  hashRes.Hash,
			"hashErr": errStrIfAny(hashErr),
			"file":    baseName,
		})
		return
	}
	if results == nil {
		results = []subtitles.Subtitle{}
	}
	ctx.JSON(http.StatusOK, gin.H{
		"osHash":  hashRes.Hash,
		"osSize":  hashRes.Size,
		"hashErr": errStrIfAny(hashErr),
		"file":    baseName,
		"results": results,
	})
}

// subExtractJobs dedupes in-flight background extractions so two players (or a
// retrying client) selecting the same track don't spawn duplicate ffmpeg runs.
// Keyed by the VTT cache key. Value is unused (presence == in flight).
var subExtractJobs sync.Map

// localSubVTTPath derives the on-disk VTT cache path for an extracted track,
// keyed by (abs, mtime, size, track) so a re-encoded/replaced source misses the
// stale cache. Lives under <cacheRoot>/subs so it shares the fast-disk volume
// and is wiped with the cache. Returns "" when no cache is configured.
func localSubVTTPath(cache *localcache.Cache, abs string, st os.FileInfo, track int) string {
	if cache == nil || st == nil {
		return ""
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d|%d", abs, st.ModTime().UnixNano(), st.Size(), track)))
	return filepath.Join(cache.Root(), "subs", hex.EncodeToString(sum[:])+".vtt")
}

// extractEmbeddedVTT runs ffmpeg to convert one embedded subtitle stream (by
// absolute ffprobe index) to WebVTT, returning the bytes. Image-based subs
// (PGS/VobSub) fail here — the frontend filters them via the probe's Image flag.
func extractEmbeddedVTT(ctx context.Context, src string, track int) ([]byte, error) {
	// -map 0:<absoluteIndex> selects the stream; ffmpeg accepts the absolute idx.
	// binary fixed/from config; user values are operands of -i or integers; exec without shell
	cmd := exec.CommandContext(ctx, "ffmpeg",
		ffHideBanner, ffLogLevel, "error",
		"-i", src,
		"-map", fmt.Sprintf("0:%d", track),
		"-c:s", "webvtt",
		"-f", "webvtt",
		"-",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

// startBgSubExtract kicks off a deduped background extraction that reads the
// (slow, uncached) source to completion and writes the VTT to the cache, then
// future requests serve it instantly. Reading an embedded text sub requires
// demuxing the WHOLE container (subtitle packets are interleaved), so on a
// multi-GB rclone file this can take minutes — hence background, not blocking
// the player. Also enqueues the source for caching so playback + a re-extract
// get the fast local copy. No-op when the job is already in flight or no cache.
func startBgSubExtract(cache *localcache.Cache, mount, scoped, abs string, st os.FileInfo, track int, vttPath string) {
	if cache == nil || vttPath == "" {
		return
	}
	if _, loaded := subExtractJobs.LoadOrStore(vttPath, struct{}{}); loaded {
		return // already extracting this exact (file, track)
	}
	cache.Enqueue(mount, scoped, abs, st.Size()) // prime the fast-disk copy
	go func() {
		defer subExtractJobs.Delete(vttPath)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		data, err := extractEmbeddedVTT(ctx, abs, track)
		if err != nil {
			return // leave no file; the client retry triggers a fresh attempt
		}
		persistVTT(vttPath, data) // atomic temp+rename
	}()
}

func serveVTTBytes(c *gin.Context, data []byte) {
	c.Header(httpshared.ContentType, httpshared.MIMEVTT)
	c.Header(httpshared.CacheControl, "public, max-age=3600")
	_, _ = c.Writer.Write(data)
}

// persistVTT atomically caches an extracted VTT (write temp + rename) so a
// concurrent reader never sees a half-written file. No-op when vttPath is "".
func persistVTT(vttPath string, data []byte) {
	if vttPath == "" {
		return
	}
	// #nosec G301 -- media/cache dir; 0755 intentional so the media server can read it
	if err := os.MkdirAll(filepath.Dir(vttPath), 0o755); err != nil {
		return
	}
	tmp := vttPath + ".tmp"
	// media/cache file; 0644 intentional for readability
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, vttPath)
}

// subtrackReq is the resolved subtitle-extract request (post validation).
type subtrackReq struct {
	mount, scoped, abs string
	st                 os.FileInfo
	track              int
}

// parseSubtrackReq validates the query params + mount access and resolves the
// file. Returns ok=false (after writing the error response) on any failure.
func parseSubtrackReq(b *lb.Browser, c *gin.Context) (subtrackReq, bool) {
	mount, path, trackStr := c.Query("mount"), c.Query("path"), c.Query("track")
	if mount == "" || path == "" || trackStr == "" {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "missing mount, path or track")
		return subtrackReq{}, false
	}
	if !CheckMountAccess(b, c, mount) {
		return subtrackReq{}, false
	}
	track, err := strconv.Atoi(trackStr)
	if err != nil {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid track index")
		return subtrackReq{}, false
	}
	scoped := ScopePath(b, c, mount, path)
	abs, err := b.ResolvePath(mount, scoped)
	if err != nil {
		httpshared.RespondError(c, http.StatusBadRequest, err)
		return subtrackReq{}, false
	}
	st, _ := os.Stat(abs)
	return subtrackReq{mount: mount, scoped: scoped, abs: abs, st: st, track: track}, true
}

// serveCachedVTT serves a previously-extracted VTT from disk. Returns true when
// it handled the request.
func serveCachedVTT(c *gin.Context, vttPath string) bool {
	if vttPath == "" {
		return false
	}
	// #nosec G304 -- path validado por Browser.ResolvePath (guarda traversal/symlink) ou derivado de hash/config interna
	data, err := os.ReadFile(vttPath)
	if err != nil {
		return false
	}
	serveVTTBytes(c, data)
	return true
}

// extractAndServe extracts the track synchronously (bounded by timeout), caches
// it under vttPath, and serves it; 502 on ffmpeg error.
func extractAndServe(c *gin.Context, src string, track int, timeout time.Duration, vttPath string) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
	defer cancel()
	data, err := extractEmbeddedVTT(ctx, src, track)
	if err != nil {
		httpshared.RespondError(c, http.StatusBadGateway, err)
		return
	}
	persistVTT(vttPath, data)
	serveVTTBytes(c, data)
}

// LocalSubtitleExtract handles GET /api/local/subtrack?mount=&path=&track=
// Serves an embedded subtitle track as WebVTT. To avoid the old 2-minute hang →
// 502 on large rclone files (extraction must demux the whole container), it:
//  1. serves a previously-extracted VTT from the on-disk cache instantly;
//  2. else extracts SYNCHRONOUSLY when the source is on fast disk (a ready cache
//     copy) — seconds;
//  3. else (slow, uncached mount) kicks off a background extraction and returns
//     503 {code:"extracting"} so the client can retry shortly instead of hanging.
func LocalSubtitleExtract(b *lb.Browser, cache *localcache.Cache) gin.HandlerFunc {
	return func(c *gin.Context) {
		if mount := c.Query("mount"); mount != "" && b.MountEncrypted(mount) {
			localSubtitleExtractEncrypted(b, cache, c)
			return
		}
		req, ok := parseSubtrackReq(b, c)
		if !ok {
			return
		}
		vttPath := localSubVTTPath(cache, req.abs, req.st, req.track)
		// 1) Already-extracted VTT on disk → instant.
		if serveCachedVTT(c, vttPath) {
			return
		}
		// 2) Fast-disk source (a ready cache copy) → extract synchronously.
		if cp, hit := cacheReady(cache, req.mount, req.scoped); hit {
			extractAndServe(c, cp.abs, req.track, 60*time.Second, vttPath)
			return
		}
		// 3a) No cache infra → legacy synchronous extract (small local files).
		if cache == nil || req.st == nil {
			extractAndServe(c, req.abs, req.track, 2*time.Minute, vttPath)
			return
		}
		// 3b) Slow uncached mount → background-extract + 503 so the client polls.
		startBgSubExtract(cache, req.mount, req.scoped, req.abs, req.st, req.track, vttPath)
		httpshared.RespondErrorMessageFields(c, http.StatusServiceUnavailable, "extracting embedded subtitle — retry shortly", gin.H{
			"code":          "extracting",
			"retryAfterSec": 10,
		})
	}
}

// localSubtitleExtractEncrypted extracts an embedded track from an encrypted
// mount through the decrypted loopback source. It is synchronous: the local
// cache copies bytes, so enqueueing a ciphertext copy would be useless.
func localSubtitleExtractEncrypted(b *lb.Browser, cache *localcache.Cache, c *gin.Context) {
	mount, path := c.Query("mount"), c.Query("path")
	trackStr := c.Query("track")
	if path == "" || trackStr == "" {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "missing mount, path or track")
		return
	}
	if !CheckMountAccess(b, c, mount) {
		return
	}
	track, err := strconv.Atoi(trackStr)
	if err != nil {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid track index")
		return
	}
	scoped := ScopePath(b, c, mount, path)
	rc, size, err := b.OpenFileFor(mount, path, scopeUser(c))
	if err != nil {
		httpshared.RespondErrorMessage(c, http.StatusNotFound, httpshared.ErrFileNotFound)
		return
	}
	_ = rc.Close()
	abs, jerr := b.JoinPathFor(mount, scoped, "")
	if jerr != nil {
		abs = mount + "/" + scoped
	}
	var vttPath string
	if cache != nil {
		// Same cache layout as the plaintext path; mtime is 0 because the
		// plaintext stat does not exist for encrypted files.
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d|%d", abs, 0, size, track)))
		vttPath = filepath.Join(cache.Root(), "subs", hex.EncodeToString(sum[:])+".vtt")
		if serveCachedVTT(c, vttPath) {
			return
		}
	}
	src, serr := serveDecryptedMount(b, mount, path, scopeUser(c))
	if serr != nil {
		httpshared.RespondError(c, http.StatusInternalServerError, serr)
		return
	}
	defer src.Close()
	extractAndServe(c, src.URL(), track, 2*time.Minute, vttPath)
}

// detectLangFromName is a tiny ISO-639 guesser from filename — covers the
// common cases for sidecar files. Reuses no streamer code so handlers stay
// self-contained.
func detectLangFromName(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "pt-br"), strings.Contains(lower, "pt_br"), strings.Contains(lower, ".pob."), strings.Contains(lower, ".ptb."):
		return "pt-BR"
	case strings.Contains(lower, "pt-pt"), strings.Contains(lower, "pt_pt"):
		return "pt-PT"
	case strings.Contains(lower, ".pt."), strings.Contains(lower, ".por."), strings.Contains(lower, "portugue"):
		return "pt"
	case strings.Contains(lower, ".en."), strings.Contains(lower, ".eng."), strings.Contains(lower, "english"):
		return "en"
	case strings.Contains(lower, ".es."), strings.Contains(lower, ".spa."), strings.Contains(lower, "spanish"):
		return "es"
	case strings.Contains(lower, ".fr."), strings.Contains(lower, ".fra."), strings.Contains(lower, "french"):
		return "fr"
	}
	return ""
}

func errStrIfAny(e error) string {
	if e == nil {
		return ""
	}
	return e.Error()
}
