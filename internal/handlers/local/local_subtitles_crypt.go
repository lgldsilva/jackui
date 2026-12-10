package local

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"path"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/subtitles"
)

// Subtitle routes on an encrypted mount (T026). On disk a file only exists
// under its protected name, so every one of them resolves through the crypto
// layer (Browser.OpenFileFor / List) instead of stat-ing the plaintext path.

// maxSidecarBytes bounds a sidecar read through the decrypted view: subtitles
// are kilobytes, and the body is buffered to convert SRT to WebVTT.
const maxSidecarBytes = 16 << 20

// encryptedAutoFetcher is the auto-fetch entry point that hashes through an
// opener (the decrypted view). A fetcher without it skips encrypted files.
type encryptedAutoFetcher interface {
	StartLocalFrom(hashKey string, fileIdx int, name string, open subtitles.LocalOpener)
}

// openEncrypted opens rel through the decrypted view. false means the error
// response was written: 404 for a missing file, a generic 500 otherwise (the
// key-store error is never echoed).
func openEncrypted(c *gin.Context, b *lb.Browser, mount, rel string) (io.ReadSeekCloser, int64, bool) {
	rc, size, err := b.OpenFileFor(mount, rel, scopeUser(c))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			httpshared.RespondErrorMessage(c, http.StatusNotFound, httpshared.ErrFileNotFound)
			return nil, 0, false
		}
		httpshared.RespondErrorMessage(c, http.StatusInternalServerError, errCannotOpenEncrypted)
		return nil, 0, false
	}
	return rc, size, true
}

// errCannotOpenEncrypted is the generic answer for a key-store or container
// failure on an encrypted mount.
const errCannotOpenEncrypted = "cannot open the encrypted file"

// openEncryptedMeta proves rel exists and returns its plaintext size.
func openEncryptedMeta(c *gin.Context, b *lb.Browser, mount, rel string) (int64, bool) {
	rc, size, ok := openEncrypted(c, b, mount, rel)
	if ok {
		_ = rc.Close()
	}
	return size, ok
}

// localProbeEncrypted probes the decrypted loopback view. The cache key is the
// logical path plus the plaintext size: there is no plaintext mtime.
func localProbeEncrypted(c *gin.Context, b *lb.Browser, mount, p string) {
	size, ok := openEncryptedMeta(c, b, mount, p)
	if !ok {
		return
	}
	src, err := serveDecryptedMount(b, mount, p, scopeUser(c))
	if err != nil {
		httpshared.RespondErrorMessage(c, http.StatusInternalServerError, errCannotOpenEncrypted)
		return
	}
	defer src.Close()
	key := localProbeKey{path: "enc:" + mount + "\x00" + ScopePath(b, c, mount, p), mtime: size}
	serveCachedProbe(c, key, src.URL())
}

// localSidecarsEncrypted lists the subtitles next to the video from the
// namespace's plaintext listing.
func localSidecarsEncrypted(c *gin.Context, b *lb.Browser, mount, p string) {
	scoped := ScopePath(b, c, mount, p)
	dir := path.Dir(filepath.ToSlash(scoped))
	if dir == "." {
		dir = ""
	}
	entries, err := b.ListContext(c.Request.Context(), mount, dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			httpshared.RespondErrorMessage(c, http.StatusNotFound, httpshared.ErrFileNotFound)
			return
		}
		httpshared.RespondErrorMessage(c, http.StatusBadGateway, "cannot list the encrypted directory")
		return
	}
	cands := make([]sidecarCandidate, 0, len(entries))
	for _, e := range entries {
		cands = append(cands, sidecarCandidate{name: e.Name, size: e.Size, isDir: e.IsDir})
	}
	base := path.Base(filepath.ToSlash(p))
	subs := rankSidecars(cands, strings.TrimSuffix(base, path.Ext(base)))
	if subs == nil {
		subs = []localSidecarSub{}
	}
	c.JSON(http.StatusOK, subs)
}

// readSidecarEncrypted reads one sidecar through the decrypted view. name is
// already a single sanitized segment; the path goes through OpenFileFor, so
// traversal and user scoping are enforced there.
func readSidecarEncrypted(c *gin.Context, b *lb.Browser, mount, p, name string) ([]byte, bool) {
	rc, size, ok := openEncrypted(c, b, mount, path.Join(path.Dir(filepath.ToSlash(p)), name))
	if !ok {
		return nil, false
	}
	defer rc.Close()
	if size > maxSidecarBytes {
		httpshared.RespondErrorMessage(c, http.StatusRequestEntityTooLarge, "subtitle file too large")
		return nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(rc, maxSidecarBytes))
	if err != nil {
		httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "cannot read the encrypted file")
		return nil, false
	}
	return raw, true
}

// localSubtitlesAutoEncrypted is LocalSubtitlesAuto over the decrypted view:
// the OpenSubtitles hash is of the media, never of the container.
func localSubtitlesAutoEncrypted(c *gin.Context, b *lb.Browser, subClient *subtitles.Client, mount, p string) {
	rc, size, ok := openEncrypted(c, b, mount, p)
	if !ok {
		return
	}
	defer rc.Close()
	var (
		hashRes streamer.HashResult
		hashErr = errors.New("file too small for OS hash")
	)
	if size >= 64*1024 {
		hashRes, hashErr = streamer.ComputeFileOSHash(rc, size)
	}
	name := path.Base(filepath.ToSlash(p))
	opts := buildSearchOpts(strings.TrimSuffix(name, path.Ext(name)), c.DefaultQuery("langs", "pt-BR,pt"), hashRes, hashErr)
	serveAutoSubtitles(c, subClient, name, opts, hashRes, hashErr)
}

// startLocalAutoFetch kicks the background subtitle fetch for a played or
// polled local file: by path on a plaintext mount, through the decrypted view
// on an encrypted one. false means nothing was started (a fetcher that cannot
// hash through an opener skips encrypted files).
func startLocalAutoFetch(fetcher subtitleAutoFetcher, b *lb.Browser, mount, p, user, abs string) bool {
	hashKey := localInfoHash(mount, p)
	name := filepath.Base(p)
	if !b.MountEncrypted(mount) {
		fetcher.StartLocal(hashKey, 0, name, abs)
		return true
	}
	ef, ok := fetcher.(encryptedAutoFetcher)
	if !ok {
		return false
	}
	ef.StartLocalFrom(hashKey, 0, name, func() (io.ReadSeekCloser, int64, error) {
		return b.OpenFileFor(mount, p, user)
	})
	return true
}
