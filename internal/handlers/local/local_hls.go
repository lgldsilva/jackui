package local

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/localcache"
	"github.com/lgldsilva/jackui/internal/localstream"
	"github.com/lgldsilva/jackui/internal/middleware"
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
		abs, stat, size, open, knownDur, ok := resolveLocalHLSInput(c, b, cache, mount, scoped)
		if !ok {
			return
		}
		sess, err := startLocalHLSSession(c, mgr, reg, localHLSSource{
			mount: mount, path: scoped, abs: abs, stat: stat, size: size, open: open,
			nativeHLS: httpshared.NativeHLSParam(c), knownDur: knownDur,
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
func resolveLocalHLSInput(c *gin.Context, b *lb.Browser, cache *localcache.Cache, mount, scoped string) (string, os.FileInfo, int64, func() (io.ReadSeekCloser, int64, error), float64, bool) {
	if b.MountEncrypted(mount) {
		// No readable path exists: size comes from the container header and the
		// probe reads the decrypted loopback view.
		rc, size, err := b.OpenFileFor(mount, scoped, "")
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusNotFound, httpshared.ErrFileNotFound)
			return "", nil, 0, nil, 0, false
		}
		_ = rc.Close()
		src, err := serveDecryptedMount(b, mount, scoped, "")
		if err != nil {
			return "", nil, 0, nil, 0, false
		}
		knownDur := 0.0
		if probe, perr := probeLocalFile(c.Request.Context(), src.URL()); perr == nil {
			knownDur = probe.DurationSec
		}
		src.Close()
		open := func() (io.ReadSeekCloser, int64, error) { return b.OpenFileFor(mount, scoped, "") }
		return "", nil, size, open, knownDur, true
	}
	abs, stat, err := resolveLocalFileStat(b, mount, scoped)
	if err != nil || abs == "" {
		return "", nil, 0, nil, 0, false
	}
	if cp, ok := cacheReady(cache, mount, scoped); ok {
		abs, stat = cp.abs, cp.stat
	}
	knownDur := 0.0
	if probe, perr := probeLocalFile(c.Request.Context(), abs); perr == nil {
		knownDur = probe.DurationSec
	}
	return abs, stat, stat.Size(), nil, knownDur, true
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
	mount, path, abs string
	stat             os.FileInfo
	size             int64
	// open, when set, returns a fresh plaintext handle (encrypted mounts);
	// abs is empty in that case.
	open       func() (io.ReadSeekCloser, int64, error)
	nativeHLS  bool
	knownDur   float64
	audioOnly  bool // pure-audio file → `-vn` AAC HLS (no video map)
	audioTrack int  // chosen audio track (absolute index from the probe; <0 = first/default)
}

func startLocalHLSSession(c *gin.Context, mgr *transcode.HLSSessionManager, reg *localstream.Registry, src localHLSSource) (*transcode.HLSSession, error) {
	key := localSessionKey(src.mount, src.path)
	if src.audioTrack >= 0 {
		key += fmt.Sprintf("-a%d", src.audioTrack) // session per track: switching audio doesn't reuse the cache
	}
	key += httpshared.PlaybackSessionSuffix(c)
	size := src.size
	var f io.ReadSeekCloser
	if src.open != nil {
		rc, n, oerr := src.open()
		if oerr != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, oerr)
			return nil, oerr
		}
		f, size = rc, n
	} else {
		of, oerr := os.Open(src.abs)
		if oerr != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, oerr)
			return nil, oerr
		}
		f = of
	}
	// Wrap the file in a metered, read-ahead Session before handing it to the
	// transcoder: ffmpeg's Range reads now feed the speed indicator and benefit
	// from aligned read-ahead on slow mounts. The HLS session owns the handle
	// and closes it when it stops (it outlives this request). The metering key
	// (transferKeyHLS == key+"-hls") is what /local/transfer-status looks up.
	source := mountSource(reg, key+"-hls", f, size)
	sess, err := mgr.GetOrStart(c.Request.Context(), transcode.HLSStartOpts{
		Key:              key,
		Source:           source,
		SourceSize:       size,
		NativeHLS:        src.nativeHLS,
		KnownDurationSec: src.knownDur,
		// Local files are complete & seekable → always VOD when the duration is
		// known (incl. Safari/iOS native HLS), regardless of the global vodMode.
		// EVENT/live is the last resort for unknown-duration streams only.
		ForceVOD:   true,
		AudioOnly:  src.audioOnly,
		AudioTrack: src.audioTrack,
		Owner:      auth.UserKey(c),
	})
	if err != nil {
		// GetOrStart owns the source and has already closed it, including when
		// the session cap refuses the start.
		httpshared.RespondError(c, httpshared.HLSStartStatus(err), err)
		return nil, err
	}
	return sess, nil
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
func mountSource(reg *localstream.Registry, meterKey string, f localstream.ReadSeekCloser, size int64) io.ReadSeekCloser {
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
			buildLocalVODPlaylist(sess.DurationSec, segURL))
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
		sess := resolveLocalSession(c, mgr, mount, scoped)
		if sess == nil {
			return
		}
		httpshared.EnsureVODSegment(sess, segName)
		httpshared.ServeSegment(c, sess, segName)
	}
}

func validSegName(name string) bool {
	return !strings.ContainsAny(name, "/\\") && !strings.Contains(name, "..")
}

func validLocalSegPath(b *lb.Browser, mount, path string) bool {
	_, err := b.ResolvePath(mount, path)
	return err == nil
}

func resolveLocalSession(c *gin.Context, mgr *transcode.HLSSessionManager, mount, path string) *transcode.HLSSession {
	// EffectiveKey must match the master's — native_hls E audio rodam em toda seg URL.
	raw := localSessionKey(mount, path)
	if a := httpshared.ParseIntOr(c.Query("audio"), -1); a >= 0 {
		raw += fmt.Sprintf("-a%d", a)
	}
	raw += httpshared.PlaybackSessionSuffix(c)
	key := mgr.EffectiveKey(raw, httpshared.NativeHLSParam(c))
	sess, err := mgr.Peek(key)
	if err != nil {
		httpshared.RespondErrorMessage(c, http.StatusNotFound, "session not active — request the playlist again")
		return nil
	}
	return sess
}
