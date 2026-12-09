package local

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	lb "github.com/lgldsilva/jackui/internal/local"

	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

// localVideoExts mirrors the frontend's video detection — only these get a
// frame preview via ffmpeg seek.
var localVideoExts = map[string]bool{
	".mp4": true, ".m4v": true, ".mkv": true, ".avi": true, ".mov": true, ".wmv": true,
	".webm": true, ".flv": true, ".mpeg": true, ".mpg": true, ".ts": true, ".m2ts": true,
}

// localHeicExts are Apple HEIF/HEIC still images that Chrome/Firefox cannot
// decode natively — converted server-side via heif-convert (with ffmpeg fallback).
var localHeicExts = map[string]bool{
	".heic": true, ".heif": true,
}

// localImageExts are standard raster images served as resized JPEG thumbnails.
var localImageExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true,
	".bmp": true, ".avif": true, ".tif": true, ".tiff": true, ".jxl": true,
}

type thumbMediaKind int

const (
	thumbKindUnsupported thumbMediaKind = iota
	thumbKindVideo
	thumbKindHeic
	thumbKindImage
)

func classifyThumbKind(path string) thumbMediaKind {
	ext := strings.ToLower(filepath.Ext(path))
	switch {
	case localVideoExts[ext]:
		return thumbKindVideo
	case localHeicExts[ext]:
		return thumbKindHeic
	case localImageExts[ext]:
		return thumbKindImage
	default:
		return thumbKindUnsupported
	}
}

// heifConvertPaths lists fixed system locations for libheif's heif-convert so
// we never resolve the binary from an untrusted PATH. Overridable in tests.
var heifConvertPaths = []string{
	"/usr/bin/heif-convert",
	"/usr/local/bin/heif-convert",
}

func resolveHeifConvert() string {
	for _, p := range heifConvertPaths {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// parseThumbWidth clamps ?w= to a small fixed set of cache buckets so arbitrary
// query values cannot blow up the disk cache.
func parseThumbWidth(c *gin.Context) int {
	raw := c.Query("w")
	if raw == "" {
		return 320
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return 320
	}
	switch {
	case v <= 160:
		return 160
	case v <= 320:
		return 320
	case v <= 640:
		return 640
	default:
		return 1600
	}
}

func LocalThumb(b *lb.Browser) gin.HandlerFunc {
	return func(c *gin.Context) { localThumbHandler(b, c) }
}

func localThumbHandler(b *lb.Browser, c *gin.Context) {
	mount := c.Query("mount")
	path := c.Query("path")
	if mount == "" || path == "" {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrMissingMountOrPathParam)
		return
	}
	if !CheckMountAccess(b, c, mount) {
		return
	}
	kind := classifyThumbKind(path)
	if kind == thumbKindUnsupported {
		c.Status(http.StatusNoContent)
		return
	}
	src, ok := resolveThumbSource(b, c, mount, path, kind)
	if !ok {
		return
	}
	if src.release != nil {
		defer src.release()
	}
	at := 0
	if kind == thumbKindVideo {
		at = parseAt(c)
	}
	width := parseThumbWidth(c)
	cacheDir := localThumbCacheDir
	cachePath := thumbCachePath(cacheDir, src.key, src.version, at, width)
	if serveCachedThumb(c, cachePath) {
		return
	}
	// A previous attempt failed (e.g. a 4K HDR HEVC frame ffmpeg can't decode
	// quickly): don't re-spend ~12s on every listing — serve 204 until the
	// marker expires. Cleared automatically once a thumb succeeds.
	if negativeThumbFresh(cachePath) {
		c.Status(http.StatusNoContent)
		return
	}
	out := captureThumb(c, kind, src.capture, at, width, cacheDir, cachePath)
	if len(out) == 0 {
		c.Status(http.StatusNoContent)
		return
	}
	c.Header(httpshared.CacheControl, httpshared.CachePublicDay)
	c.Data(http.StatusOK, httpshared.MIMEJPEG, out)
}

// thumbSource is what a thumbnail is captured from and cached under.
type thumbSource struct {
	key     string // cache identity
	version int64  // invalidates the cache when the file changes
	capture string // path or URL ffmpeg/heif-convert reads
	release func() // stops the loopback server of an encrypted source
}

// resolveThumbSource validates the request's file and returns where to capture
// it from. On failure it has already answered the request.
func resolveThumbSource(b *lb.Browser, c *gin.Context, mount, path string, kind thumbMediaKind) (thumbSource, bool) {
	if b.MountEncrypted(mount) {
		return encryptedThumbSource(b, c, mount, path, kind)
	}
	abs, err := resolveLocalAbs(b, mount, ScopePath(b, c, mount, path))
	if err != nil {
		httpshared.RespondError(c, http.StatusBadRequest, err)
		return thumbSource{}, false
	}
	if abs == "" {
		c.Status(http.StatusNotFound)
		return thumbSource{}, false
	}
	var mtime int64
	if st, serr := os.Stat(abs); serr == nil { // abs was validated by ResolvePath
		mtime = st.ModTime().UnixNano()
	}
	return thumbSource{key: abs, version: mtime, capture: abs}, true
}

// encryptedThumbSource has no readable path on disk: it validates the entry
// through the Browser and hands ffmpeg the decrypted loopback URL. The cache key
// is the logical (mount, user, path) and never reaches the filesystem.
// heif-convert needs a real path, so HEIC thumbnails are unavailable here.
func encryptedThumbSource(b *lb.Browser, c *gin.Context, mount, path string, kind thumbMediaKind) (thumbSource, bool) {
	if kind == thumbKindHeic {
		c.Status(http.StatusNoContent)
		return thumbSource{}, false
	}
	user := scopeUser(c)
	rc, size, err := b.OpenFileFor(mount, path, user)
	if err != nil {
		c.Status(http.StatusNotFound)
		return thumbSource{}, false
	}
	_ = rc.Close()
	srv, err := serveDecryptedMount(b, mount, path, user)
	if err != nil {
		httpshared.RespondError(c, http.StatusInternalServerError, err)
		return thumbSource{}, false
	}
	key := "enc\x00" + mount + "\x00" + user + "\x00" + path
	return thumbSource{key: key, version: size, capture: srv.URL(), release: srv.Close}, true
}

func resolveLocalAbs(b *lb.Browser, mount, path string) (string, error) {
	abs, err := b.ResolvePath(mount, path)
	if err != nil {
		return "", err
	}
	stat, err := os.Stat(abs)
	if err != nil || stat.IsDir() {
		return "", nil
	}
	return abs, nil
}

func parseAt(c *gin.Context) int {
	at := 10
	if v, e := strconv.Atoi(c.Query("at")); e == nil && v >= 0 {
		at = v
	}
	return at
}

// localThumbSem caps how many local-thumbnail ffmpeg jobs run at once. Listing
// a folder full of 4K HDR HEVC files would otherwise spawn one heavy ffmpeg per
// file simultaneously and peg the (often ARM) host — the symptom that froze the
// UI. 2 keeps things moving without serializing fully. Mirrors the health
// probe's semaphore pattern (internal/streamer/health.go).
var localThumbSem = make(chan struct{}, 2)

// localThumbCacheDir is where generated thumbnails AND negative-result markers
// live. Defaults to a temp dir (fine for tests); main() repoints it at the
// persistent stream DataDir via SetLocalThumbCacheDir so thumbs survive
// restarts instead of being regenerated every boot.
var localThumbCacheDir = filepath.Join(os.TempDir(), "jackui-local-thumbs")

const (
	localThumbTimeout = 12 * time.Second
	// negativeThumbTTL bounds how long a failed-capture marker suppresses
	// retries. Long enough to avoid hammering ffmpeg on every listing of a file
	// it can't decode; short enough that a transient failure self-heals.
	negativeThumbTTL = 24 * time.Hour
)

// SetLocalThumbCacheDir points the local-thumbnail cache at a persistent
// directory. Called once at startup; no-op on empty input.
func SetLocalThumbCacheDir(dir string) {
	if dir != "" {
		localThumbCacheDir = dir
	}
}

// thumbCachePath derives the cache file from the source identity and its
// version (mtime for a plaintext file, plaintext size for an encrypted one). It
// never touches the disk: callers pass only identities they already validated.
func thumbCachePath(cacheDir, key string, version int64, at, width int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d|%d", key, version, at, width)))
	return filepath.Join(cacheDir, fmt.Sprintf("%x", sum[:16])+".jpg")
}

// negativeMarkerPath is the sibling marker recording a failed capture for a
// given cache key (so we don't retry a doomed ffmpeg on every listing).
func negativeMarkerPath(cachePath string) string { return cachePath + ".empty" }

// negativeThumbFresh reports whether a recent failed-capture marker exists,
// meaning we should short-circuit to 204 instead of re-running ffmpeg.
func negativeThumbFresh(cachePath string) bool {
	st, err := os.Stat(negativeMarkerPath(cachePath))
	if err != nil {
		return false
	}
	return time.Since(st.ModTime()) < negativeThumbTTL
}

func serveCachedThumb(c *gin.Context, cachePath string) bool {
	// #nosec G304 -- path validado por Browser.ResolvePath (guarda traversal/symlink) ou derivado de hash/config interna
	data, err := os.ReadFile(cachePath)
	if err != nil {
		return false
	}
	c.Header(httpshared.CacheControl, httpshared.CachePublicDay)
	c.Data(http.StatusOK, httpshared.MIMEJPEG, data)
	return true
}

func captureThumb(c *gin.Context, kind thumbMediaKind, abs string, at, width int, cacheDir, cachePath string) []byte {
	ctx, cancel := context.WithTimeout(c.Request.Context(), localThumbTimeout)
	defer cancel()
	// Limit concurrent ffmpeg/heif jobs; if the client navigates away before a
	// slot frees up, bail cheaply rather than piling on heavy decodes.
	select {
	case localThumbSem <- struct{}{}:
		defer func() { <-localThumbSem }()
	case <-ctx.Done():
		return nil
	}
	var out []byte
	switch kind {
	case thumbKindVideo:
		out = captureVideoFrame(ctx, abs, at, width)
	case thumbKindHeic:
		out = captureHeicThumb(ctx, abs, width)
	case thumbKindImage:
		out = captureImageThumb(ctx, abs, width)
	}
	// #nosec G301 -- media/cache dir; 0755 intentional so the media server can read it
	if os.MkdirAll(cacheDir, 0o755) != nil {
		return out
	}
	if len(out) > 0 {
		// media/cache file; 0644 intentional for readability
		_ = os.WriteFile(cachePath, out, 0o644)
		_ = os.Remove(negativeMarkerPath(cachePath)) // a success clears any stale failure
		return out
	}
	// Persist the FAILURE so repeated listings don't re-run a ~12s decode for a
	// frame ffmpeg can't produce — but only on a real decode error/timeout, not
	// when the client cancelled (navigated away) before we finished.
	if ctx.Err() != context.Canceled {
		// media/cache file; 0644 intentional for readability
		_ = os.WriteFile(negativeMarkerPath(cachePath), nil, 0o644)
	}
	return out
}

func captureVideoFrame(ctx context.Context, abs string, at, width int) []byte {
	seeks := []int{at}
	if at != 1 {
		seeks = append(seeks, 1)
	}
	scale := fmt.Sprintf("scale=%d:-2", width)
	for _, s := range seeks {
		// binary fixed/from config; user values are operands of -i or integers; exec without shell
		cmd := exec.CommandContext(ctx, ffBinary,
			ffHideBanner, ffLogLevel, "error",
			"-ss", strconv.Itoa(s),
			"-i", abs,
			"-frames:v", "1",
			"-vf", scale,
			"-q:v", "5",
			"-f", "mjpeg",
			"-y", pipe1,
		)
		if data, cerr := cmd.Output(); cerr == nil && len(data) > 0 {
			return data
		}
	}
	return nil
}

func captureImageThumb(ctx context.Context, abs string, width int) []byte {
	scale := fmt.Sprintf("scale='min(%d,iw)':-2", width)
	cmd := exec.CommandContext(ctx, ffBinary,
		ffHideBanner, ffLogLevel, "error",
		"-i", abs,
		"-frames:v", "1",
		"-vf", scale,
		"-q:v", "4",
		"-f", "mjpeg",
		"-y", pipe1,
	)
	if data, err := cmd.Output(); err == nil && len(data) > 0 {
		return data
	}
	return nil
}

// captureHeicThumb prefers libheif's heif-convert (reliable for tiled iPhone
// HEIC grids and older FFmpeg builds like Ubuntu 22.04 / Debian bookworm) and
// falls back to ffmpeg (which natively decodes HEIC on FFmpeg 7+).
func captureHeicThumb(ctx context.Context, abs string, width int) []byte {
	if bin := resolveHeifConvert(); bin != "" {
		if data := convertHeicWithLibheif(ctx, bin, abs, width); len(data) > 0 {
			return data
		}
	}
	return captureImageThumb(ctx, abs, width)
}

func convertHeicWithLibheif(ctx context.Context, bin, abs string, width int) []byte {
	tmpDir, err := os.MkdirTemp("", "jackui-heic-*")
	if err != nil {
		return nil
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	outJpg := filepath.Join(tmpDir, "out.jpg")
	cmd := exec.CommandContext(ctx, bin, "-q", "88", abs, outJpg)
	if err := cmd.Run(); err != nil {
		return nil
	}
	// Multi-image HEICs (bursts/Live Photos/depth) write out-1.jpg, out-2.jpg...
	if _, err := os.Stat(outJpg); err != nil {
		matches, _ := filepath.Glob(filepath.Join(tmpDir, "out*.jpg"))
		if len(matches) == 0 {
			return nil
		}
		outJpg = matches[0]
	}
	// If the caller wants a smaller thumbnail, scale the converted JPEG with ffmpeg.
	if width < 1600 {
		if scaled := captureImageThumb(ctx, outJpg, width); len(scaled) > 0 {
			return scaled
		}
	}
	data, err := os.ReadFile(outJpg)
	if err != nil {
		return nil
	}
	return data
}
