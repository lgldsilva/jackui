package handlers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/torrentcap"
)

const extTorrent = ".torrent"

// maxRedirects caps the redirect chain we follow manually (see newConvertClient).
const maxRedirects = 10

// validateFetchScheme allows only http/https, blocking file://, gopher://, etc.
func validateFetchScheme(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("scheme not allowed")
	}
	return nil
}

// ConvertTorrentToMagnet resolves a .torrent URL to a magnet. trusted returns,
// per request, the host:port entries the SSRF guard lets through (it follows
// runtime Jackett config changes).
func ConvertTorrentToMagnet(trusted func() []string) gin.HandlerFunc {
	return func(c *gin.Context) {
		torrentURL := c.Query("url")
		if torrentURL == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "URL required")
			return
		}

		client := newConvertClient(trusted())
		res, cerr := resolveTorrentToMagnet(c.Request.Context(), client, torrentURL)
		if cerr != nil {
			httpshared.RespondErrorMessage(c, cerr.Code, cerr.Message)
			return
		}

		c.JSON(http.StatusOK, gin.H{
			"magnet":   res.magnet,
			"infoHash": res.infoHash,
			"name":     res.name,
		})
	}
}

type convertErr struct {
	Code    int
	Message string
}

// torrentResolution is the {magnet, infoHash, name} the converter hands back,
// whether it came from a parsed .torrent body or a captured magnet redirect.
type torrentResolution struct {
	info     *metainfo.Info
	meta     *metainfo.MetaInfo
	magnet   string
	infoHash string
	name     string
}

// resolveTorrentToMagnet fetches torrentURL, following http(s) redirects manually
// (the client never auto-follows — see newConvertClient). A `magnet:` redirect is
// captured directly; otherwise the final 200 body is parsed as a .torrent.
func resolveTorrentToMagnet(ctx context.Context, client *http.Client, torrentURL string) (*torrentResolution, *convertErr) {
	current := torrentURL
	for hop := 0; hop < maxRedirects; hop++ {
		if err := validateFetchScheme(current); err != nil {
			return nil, &convertErr{http.StatusBadRequest, err.Error()}
		}
		resp, err := fetchHop(ctx, client, current)
		if err != nil {
			logFetchFailure(current, err)
			return nil, &convertErr{http.StatusBadGateway, errFetchFailed}
		}
		if !isRedirectStatus(resp.StatusCode) {
			return parseTorrentResponse(ctx, resp)
		}
		res, next, cerr := followRedirect(resp)
		if cerr != nil {
			return nil, cerr
		}
		if res != nil {
			return res, nil
		}
		current = next
	}
	return nil, &convertErr{http.StatusBadGateway, "too many redirects resolving .torrent"}
}

func isRedirectStatus(code int) bool {
	switch code {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	}
	return false
}

// followRedirect closes resp and returns either a captured magnet resolution
// (Location is a magnet: URI) or the next http(s) URL to fetch.
func followRedirect(resp *http.Response) (*torrentResolution, string, *convertErr) {
	defer func() { _ = resp.Body.Close() }()
	loc := strings.TrimSpace(resp.Header.Get("Location"))
	if loc == "" {
		return nil, "", &convertErr{http.StatusBadGateway, "redirect without Location header"}
	}
	if strings.HasPrefix(strings.ToLower(loc), "magnet:") {
		res, cerr := magnetResolution(loc)
		return res, "", cerr
	}
	u, err := resp.Location() // resolves relative redirects against the request URL
	if err != nil {
		return nil, "", &convertErr{http.StatusBadGateway, "invalid redirect Location"}
	}
	return nil, u.String(), nil
}

// magnetResolution parses a captured magnet: URI into the converter's result.
func magnetResolution(magnetURI string) (*torrentResolution, *convertErr) {
	mi, err := metainfo.ParseMagnetUri(magnetURI)
	if err != nil {
		log.Printf("[WARN] convert: indexer redirected to an unparsable magnet: %q", streamer.MagnetError(err).Error())
		return nil, &convertErr{http.StatusBadGateway, "invalid indexer magnet"}
	}
	return &torrentResolution{
		magnet:   magnetURI,
		infoHash: mi.InfoHash.HexString(),
		name:     mi.DisplayName,
	}, nil
}

// parseTorrentResponse reads the final response as a .torrent file and builds a
// magnet from its metainfo. It closes resp.
func parseTorrentResponse(ctx context.Context, resp *http.Response) (*torrentResolution, *convertErr) {
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		log.Printf("[WARN] convert: .torrent fetch to %q returned HTTP %d", responseHost(resp), resp.StatusCode)
		return nil, &convertErr{http.StatusBadGateway, errFetchFailed}
	}
	data, err := torrentcap.ReadAll(resp.Body)
	if errors.Is(err, torrentcap.ErrTooLarge) {
		log.Printf("[WARN] convert: .torrent from %q is above %d bytes", responseHost(resp), torrentcap.MaxBytes)
		return nil, &convertErr{http.StatusBadGateway, torrentcap.TooLargeMessage}
	}
	if err != nil {
		return nil, &convertErr{http.StatusInternalServerError, "failed to read torrent bytes"}
	}
	mi, err := torrentcap.Parse(ctx, data)
	if errors.Is(err, torrentcap.ErrBusy) {
		return nil, &convertErr{http.StatusServiceUnavailable, torrentcap.ErrBusy.Error()}
	}
	if err != nil {
		// The parser error describes the target's bytes; keep it server-side.
		log.Printf("[WARN] convert: body from %q is not a .torrent: %q", responseHost(resp), err.Error())
		return nil, &convertErr{http.StatusBadRequest, "failed to read torrent metainfo"}
	}
	name := ""
	var parsed *metainfo.Info
	if info, err := mi.UnmarshalInfo(); err == nil {
		parsed = &info
		name = info.Name
	}
	infoHash := mi.HashInfoBytes().HexString()
	return &torrentResolution{
		info: parsed, meta: mi,
		magnet:   buildMagnetFromMetainfo(mi, infoHash, name),
		infoHash: infoHash,
		name:     name,
	}, nil
}

func buildMagnetFromMetainfo(mi *metainfo.MetaInfo, infoHash, name string) string {
	magnet := MagnetPrefix + infoHash
	if name != "" {
		magnet += "&dn=" + url.QueryEscape(name)
	}
	for _, group := range mi.AnnounceList {
		for _, tr := range group {
			magnet += "&tr=" + url.QueryEscape(tr)
		}
	}
	if len(mi.AnnounceList) == 0 && mi.Announce != "" {
		magnet += "&tr=" + url.QueryEscape(mi.Announce)
	}
	return magnet
}

func ConvertMagnetToTorrent(s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		magnet := c.Query("magnet")
		if magnet == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "magnet link requerido")
			return
		}
		mi, err := metainfo.ParseMagnetUri(magnet)
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid magnet link")
			return
		}
		h := mi.InfoHash
		if ensureMetainfo(c, s, h, magnet) {
			return
		}
		serveTorrentFile(c, s, h, &mi)
	}
}

func ensureMetainfo(c *gin.Context, s *streamer.Streamer, h metainfo.Hash, magnet string) bool {
	path := s.MetainfoPath(h)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		return false
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	if _, err := s.Add(ctx, magnet); err != nil {
		httpshared.RespondErrorMessage(c, http.StatusGatewayTimeout, fmt.Sprintf("timeout waiting for metadata: %v", err))
		return true
	}
	return false
}

func serveTorrentFile(c *gin.Context, s *streamer.Streamer, h metainfo.Hash, mi *metainfo.Magnet) {
	path := s.MetainfoPath(h)
	f, err := openMetainfoFor(c, s, h, mi)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, torrentcap.ErrBusy) {
			status = http.StatusServiceUnavailable
		}
		httpshared.RespondErrorMessage(c, status, fmt.Sprintf("failed to read generated .torrent file: %v", err))
		return
	}
	defer func() { _ = f.Close() }()

	filename := resolveTorrentFilename(path, h, mi)
	c.Header(httpshared.ContentType, "application/x-bittorrent")
	c.Header("Cache-Control", "private, no-store") // the trackers depend on who asks
	c.Header(HeaderContentDisp, fmt.Sprintf("attachment; filename=%s", url.PathEscape(filename)))
	c.Status(http.StatusOK)
	_, _ = io.Copy(c.Writer, f)
}

// openMetainfoFor gives the cached trackers only to an administrator (or to
// everybody without auth, a single-user install): they may carry the passkey of
// another user. Anybody else gets a private torrent with the trackers of their
// own magnet.
func openMetainfoFor(c *gin.Context, s *streamer.Streamer, h metainfo.Hash, mi *metainfo.Magnet) (*os.File, error) {
	if _, authenticated := auth.ClaimsFromCtx(c); !authenticated || interactiveAdminPeerViewer(c) {
		return s.OpenCleanMetainfo(c.Request.Context(), h)
	}
	return s.OpenMetainfoWithTrackers(c.Request.Context(), h, mi.Trackers)
}

func resolveTorrentFilename(path string, h metainfo.Hash, mi *metainfo.Magnet) string {
	if loaded, err := metainfo.LoadFromFile(path); err == nil {
		if info, err := loaded.UnmarshalInfo(); err == nil && info.Name != "" {
			return info.Name + extTorrent
		}
	} else if mi.DisplayName != "" {
		return mi.DisplayName + extTorrent
	}
	return h.HexString() + extTorrent
}
