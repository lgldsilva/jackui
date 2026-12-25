package local

import (
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/localcache"
	"github.com/lgldsilva/jackui/internal/localstream"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transcode"
)

func LocalHLSMaster(b *lb.Browser, mgr *transcode.HLSSessionManager, reg *localstream.Registry, cache *localcache.Cache) gin.HandlerFunc {
	return func(c *gin.Context) {
		mount := c.Query("mount")
		path := c.Query("path")
		if mount == "" || path == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrMissingMountOrPathParam)
			return
		}
		if !CheckMountAccess(b, c, mount) {
			return
		}
		// scoped is the on-disk path (prefixed with the user's subdir on
		// UserSubpath mounts); it also keys the HLS session so two users with
		// same-named files don't collide. path stays logical for the seg URLs.
		scoped := ScopePath(b, c, mount, path)
		in, ok := resolveLocalHLSInput(c, b, cache, mount, scoped)
		if !ok {
			return
		}
		abs, stat, knownDur := in.abs, in.stat, in.knownDur
		sess, err := startLocalHLSSession(c, mgr, reg, localHLSSource{
			mount: mount, path: scoped, abs: abs, stat: stat, sessMount: in.sessMount,
			nativeHLS: httpshared.NativeHLSParam(c), knownDur: knownDur, probe: in.probe,
			audioOnly:  isAudioByExt(path),
			audioTrack: httpshared.ParseIntOr(c.Query("audio"), -1),
		})
		if err != nil {
			return
		}
		if !waitLocalPlaylist(c, sess) {
			return
		}
		buildSegURL := segURLBuilder(localSegURLOpts{
			mount: mount, path: path, token: c.Query("token"), user: c.Query("user"),
			nativeHLS: httpshared.NativeHLSParam(c), revealHidden: middleware.IsRevealHidden(c),
			audio: c.Query("audio"), playback: httpshared.PlaybackSession(c),
		})
		serveLocalPlaylist(c, sess, buildSegURL)
	}
}

// resolveLocalHLSInput resolves the file the HLS session should transcode:
// prefers the cached local copy when ready (fast disk, no rclone EIO), and
// probes the duration off it so the session can skip the slow 30s seekable
// probe (the rclone "slow to load" win). Returns ok=false (after writing any
// error) when the file can't be resolved.
func resolveLocalHLSInput(c *gin.Context, b *lb.Browser, cache *localcache.Cache, mount, scoped string) (localHLSInput, bool) {
	abs, stat, err := resolveLocalFileStat(b, mount, scoped)
	if err != nil || abs == "" {
		return localHLSInput{}, false
	}
	// Both keys name the ORIGINAL file, whichever copy ends up being read.
	in := localHLSInput{abs: abs, stat: stat, sessMount: hlsMount(c, mount, abs, stat)}
	if cp, ok := cacheReady(cache, sourceMount(c, mount, abs, stat), scoped); ok {
		in.abs, in.stat = cp.abs, cp.stat
	}
	if probe, perr := probeLocalFile(c.Request.Context(), in.abs); perr == nil {
		in.knownDur = probe.DurationSec
		in.probe = probe
	}
	return in, true
}

// localHLSInput is what an HLS session reads (the cached copy when ready) plus
// the session-key mount of the file it stands for.
type localHLSInput struct {
	probe     localProbe
	abs       string
	stat      os.FileInfo
	knownDur  float64
	sessMount string
}

func resolveLocalFileStat(b *lb.Browser, mount, path string) (string, os.FileInfo, error) {
	abs, err := b.ResolvePath(mount, path)
	if err != nil {
		return "", nil, err
	}
	stat, err := os.Stat(abs)
	if err != nil {
		return "", nil, err
	}
	if stat.IsDir() {
		return "", nil, fmt.Errorf(httpshared.ErrPathIsDir)
	}
	return abs, stat, nil
}

// localHLSSource bundles everything needed to start a local-file HLS session:
// where the file lives (mount/path key it under, abs is what we open), its stat
// (size), and the per-request transcode hints (native HLS client, known
// duration). Grouped into a struct to keep startLocalHLSSession's signature lean.
type localHLSSource struct {
	probe            localProbe
	mount, path, abs string
	sessMount        string // hlsMount of the source; "" = the caller's plain view of mount
	stat             os.FileInfo
	nativeHLS        bool
	knownDur         float64
	audioOnly        bool // pure-audio file → `-vn` AAC HLS (no video map)
	audioTrack       int  // chosen audio track (absolute index from the probe; <0 = first/default)
}

// localHLSKey is the one place a local HLS session key is built, so the
// playlist that starts a session and the segments that look it up cannot drift.
func localHLSKey(c *gin.Context, sessMount, path string, audioTrack int) string {
	key := localSessionKey(sessMount, path)
	if audioTrack >= 0 {
		key += fmt.Sprintf("-a%d", audioTrack) // session per track: switching audio doesn't reuse the cache
	}
	return key + httpshared.PlaybackSessionSuffix(c)
}

func startLocalHLSSession(c *gin.Context, mgr *transcode.HLSSessionManager, reg *localstream.Registry, src localHLSSource) (*transcode.HLSSession, error) {
	plain := sessionMount(c, src.mount)
	if src.sessMount == "" {
		src.sessMount = plain
	}
	key := localHLSKey(c, src.sessMount, src.path, src.audioTrack)
	// The speed indicator is looked up by mount and path alone.
	meterKey := localHLSKey(c, plain, src.path, src.audioTrack) + "-hls"
	f, oerr := os.Open(src.abs)
	if oerr != nil {
		httpshared.RespondError(c, http.StatusInternalServerError, oerr)
		return nil, oerr
	}
	// Wrap the file in a metered, read-ahead Session before handing it to the
	// transcoder: ffmpeg's Range reads now feed the speed indicator and benefit
	// from aligned read-ahead on slow mounts. The HLS session owns the handle
	// and closes it when it stops (it outlives this request). The metering key
	// (transferKeyHLS == key+"-hls") is what /local/transfer-status looks up.
	source := mountSource(reg, meterKey, f, src.stat.Size())
	opts := transcode.HLSStartOpts{
		Playback:         httpshared.PlaybackSession(c),
		Key:              key,
		Source:           source,
		SourceSize:       src.stat.Size(),
		NativeHLS:        src.nativeHLS,
		KnownDurationSec: src.knownDur,
		// Local files are complete & seekable → always VOD when the duration is
		// known (incl. Safari/iOS native HLS), regardless of the global vodMode.
		// EVENT/live is the last resort for unknown-duration streams only.
		ForceVOD:   true,
		AudioOnly:  src.audioOnly,
		AudioTrack: src.audioTrack,
		Owner:      auth.UserKey(c),

		ConvertCost: convertCost(src.probe.media),
	}
	if src.probe.media != nil && c.Query("smart") == "1" {
		opts.PreferCopy(src.probe.media.LocalHLSCopyTracks(opts.AudioTrack))
		opts.LongCopy = longCopySource(src)
	}
	sess, err := mgr.GetOrStart(c.Request.Context(), opts)
	if err != nil {
		// GetOrStart owns the source and has already closed it, including when
		// the session cap refuses the start.
		httpshared.RespondError(c, httpshared.HLSStartStatus(err), err)
		return nil, err
	}
	return sess, nil
}

// convertCost is what encoding this file takes on a node with conversion slots:
// 8-bit H.264 up to 1080p was measured to run two at a time on the ARM edge, HEVC
// 1080p only alone. Up to 480 lines any format counts as cheap (measured with
// MPEG-4 only); above that, whatever was not measured counts as expensive.
func convertCost(m *streamer.ProbeResult) int {
	const cheap, expensive = 1, 2
	if m == nil || m.VideoHeight <= 0 || m.VideoFrameRate <= 0 || m.VideoFrameRate > 31 {
		return expensive
	}
	if m.VideoHeight <= 480 && m.VideoWidth <= 1024 {
		return cheap
	}
	if m.VideoCodec == "h264" && m.VideoPixelFormat == "yuv420p" && m.VideoHeight <= 1088 && m.VideoWidth <= 1920 {
		return cheap
	}
	return expensive
}

func longCopySource(src localHLSSource) *transcode.LongCopySource {
	m := src.probe.media
	return &transcode.LongCopySource{
		Path: src.abs, Size: src.stat.Size(), ModTime: src.stat.ModTime(),
		BFrames: m.VideoBFrames, FPS: m.VideoFrameRate, StartTime: m.StartTimeSec,
	}
}

// mountSource returns the source the transcoder reads through. With a registry
// it is an OwnedSession: metered + read-ahead, visible to /local/transfer-status
// under meterKey, and an io.Closer so the transcoder releases it (duplicate
// request, session stop, start failure). Without a registry it is the raw file.
//
// OpenOwned (NOT OpenShared): each transcode session must read through its OWN
// cursor. The meterKey is the same for every client of a (mount,path), but two
// concurrent sessions for the same file (e.g. a Chrome VOD client + a Safari
// native-HLS client = different HLS effKeys) would otherwise share ONE cursor —
// their interleaved Seek+Read thrash each other and the second client stalls.
func mountSource(reg *localstream.Registry, meterKey string, f *os.File, size int64) io.ReadSeekCloser {
	if reg == nil {
		return f
	}
	return reg.OpenOwned(meterKey, f, size)
}

func waitLocalPlaylist(c *gin.Context, sess *transcode.HLSSession) bool {
	if err := sess.WaitForMaster(c.Request.Context(), 60*time.Second); err != nil {
		httpshared.RespondErrorFields(c, http.StatusServiceUnavailable, err, gin.H{"code": "transcode_failed"})
		return false
	}
	return true
}

type localSegURLOpts struct {
	mount, path, token, user string
	nativeHLS, revealHidden  bool
	audio, playback          string
}

func segURLBuilder(opts localSegURLOpts) func(name string) string {
	return func(name string) string {
		p := url.Values{}
		p.Set("mount", opts.mount)
		p.Set("path", opts.path)
		p.Set("seg", name)
		if opts.token != "" {
			p.Set("token", opts.token)
		}
		// Audio track: the segment must hit the SAME session (keyed by audio)
		// as the master, otherwise it falls into the default session (first track).
		if opts.audio != "" {
			p.Set("audio", opts.audio)
		}
		// Propagate the admin "view as user" target so each segment request
		// re-scopes to the same subdir the master playlist resolved against.
		if opts.user != "" {
			p.Set("user", opts.user)
		}
		// Carry native_hls so the segment resolves to the same session key the
		// master created (see HLSSessionManager.EffectiveKey).
		if opts.nativeHLS {
			p.Set("native_hls", "1")
		}
		if opts.revealHidden {
			p.Set("revealHidden", "1")
		}
		if opts.playback != "" {
			p.Set("playback", opts.playback)
		}
		return "/api/local/hls/seg?" + p.Encode()
	}
}

func serveLocalPlaylist(c *gin.Context, sess *transcode.HLSSession, segURL func(string) string) {
	if sess.IsVOD() {
		c.Header(httpshared.CacheControl, httpshared.CacheNoStore)
		c.Data(http.StatusOK, httpshared.MIMEMPEGURL,
			localVODPlaylist(sess, segURL))
		return
	}
	data, rerr := os.ReadFile(filepath.Join(sess.Dir, "index.m3u8"))
	if rerr != nil {
		httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "playlist not readable")
		return
	}
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		lines[i] = segURL(trim)
	}
	c.Header(httpshared.CacheControl, httpshared.CacheNoStore)
	c.Data(http.StatusOK, httpshared.MIMEMPEGURL, []byte(strings.Join(lines, "\n")))
}

func localVODPlaylist(sess *transcode.HLSSession, segURL func(string) string) []byte {
	if durations := sess.SegmentDurations(); durations != nil {
		return buildCopiedVODPlaylist(durations, segURL)
	}
	return buildLocalVODPlaylist(sess.DurationSec, segURL)
}

// buildCopiedVODPlaylist declares the real length of segments cut on the file's
// own keyframes. Each opens on an IDR picture, but the tag is left out: segments are
// proved one by one and the last ones have not been read yet.
func buildCopiedVODPlaylist(durations []float64, segURL func(name string) string) []byte {
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:6\n")
	fmt.Fprintf(&b, "#EXT-X-TARGETDURATION:%d\n", int(math.Ceil(slices.Max(durations))))
	b.WriteString("#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:VOD\n")
	for i, d := range durations {
		fmt.Fprintf(&b, "#EXTINF:%.3f,\n%s\n", d, segURL(fmt.Sprintf("seg_%05d.ts", i)))
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return []byte(b.String())
}

// buildLocalVODPlaylist is the local-source analogue of buildVODPlaylist in
// hls.go — same VOD shape, but each segment line is the full segURL (which
// already includes mount/path/seg/token), since segments live under a custom
// query-driven endpoint instead of the torrent path scheme.
func buildLocalVODPlaylist(durationSec float64, segURL func(name string) string) []byte {
	n := int((durationSec + float64(httpshared.HLSVODSegDur) - 1) / float64(httpshared.HLSVODSegDur))
	if n < 1 {
		n = 1
	}
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	b.WriteString("#EXT-X-VERSION:6\n")
	fmt.Fprintf(&b, "#EXT-X-TARGETDURATION:%d\n", httpshared.HLSVODSegDur+1)
	b.WriteString("#EXT-X-MEDIA-SEQUENCE:0\n")
	b.WriteString("#EXT-X-PLAYLIST-TYPE:VOD\n")
	b.WriteString("#EXT-X-INDEPENDENT-SEGMENTS\n")
	for i := 0; i < n; i++ {
		d := float64(httpshared.HLSVODSegDur)
		if i == n-1 {
			if last := durationSec - float64(i*httpshared.HLSVODSegDur); last > 0 && last < d {
				d = last
			}
		}
		fmt.Fprintf(&b, "#EXTINF:%.3f,\n", d)
		segName := fmt.Sprintf("seg_%05d.ts", i)
		b.WriteString(segURL(segName))
		b.WriteString("\n")
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return []byte(b.String())
}

func LocalHLSSegment(b *lb.Browser, mgr *transcode.HLSSessionManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		mount := c.Query("mount")
		path := c.Query("path")
		segName := c.Query("seg")
		if mount == "" || path == "" || segName == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "missing mount, path or seg parameter")
			return
		}
		if !CheckMountAccess(b, c, mount) {
			return
		}
		if !validSegName(segName) {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid segment name")
			return
		}
		// Must mirror LocalHLSMaster: scope both the path validation and the
		// session-key lookup with the user's subdir, or the segment serves
		// another user's file / session.
		scoped := ScopePath(b, c, mount, path)
		if !validLocalSegPath(b, mount, scoped) {
			return
		}
		sessMount, ok := segmentSessionMount(c, b, mount, scoped)
		if !ok {
			httpshared.RespondErrorMessage(c, http.StatusNotFound, httpshared.ErrFileNotFound)
			return
		}
		sess := resolveLocalSession(c, mgr, sessMount, scoped)
		if sess == nil {
			return
		}
		httpshared.EnsureVODSegment(sess, segName)
		httpshared.ServeSegment(c, sess, segName)
	}
}

// segmentSessionMount is the session mount key a segment request must present.
// A replaced or removed source no longer matches its session: the player asks
// for the playlist again and gets the file that is there now.
func segmentSessionMount(c *gin.Context, b *lb.Browser, mount, scoped string) (string, bool) {
	if access.FromContext(c) == nil {
		return sessionMount(c, mount), true
	}
	abs, stat, err := resolveLocalFileStat(b, mount, scoped)
	if err != nil {
		return "", false
	}
	return hlsMount(c, mount, abs, stat), true
}

func validSegName(name string) bool {
	return !strings.ContainsAny(name, "/\\") && !strings.Contains(name, "..")
}

func validLocalSegPath(b *lb.Browser, mount, path string) bool {
	_, err := b.ResolvePath(mount, path)
	return err == nil
}

func resolveLocalSession(c *gin.Context, mgr *transcode.HLSSessionManager, sessMount, path string) *transcode.HLSSession {
	// EffectiveKey must match the master's — native_hls E audio rodam em toda seg URL.
	raw := localHLSKey(c, sessMount, path, httpshared.ParseIntOr(c.Query("audio"), -1))
	key := mgr.EffectiveKey(raw, httpshared.NativeHLSParam(c))
	sess, err := mgr.PeekPlayback(key, auth.UserKey(c), httpshared.PlaybackSession(c))
	if httpshared.HLSStartStatus(err) == http.StatusGone {
		c.Status(http.StatusGone)
		return nil
	}
	if err != nil {
		httpshared.RespondErrorMessage(c, http.StatusNotFound, "session not active — request the playlist again")
		return nil
	}
	return sess
}
