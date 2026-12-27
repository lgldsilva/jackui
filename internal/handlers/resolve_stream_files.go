package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/jackett"
	"github.com/lgldsilva/jackui/internal/streamer"
)

type FileResolver interface {
	SaveMetainfo(*metainfo.MetaInfo) error
	ResolveMetainfo(context.Context, string) (metainfo.Hash, error)
	CachedFiles(metainfo.Hash) []streamer.FileInfo
}

type previewRequest struct {
	PinHash string `json:"pinHash"`
	Magnet  string `json:"magnet"`
	URL     string `json:"url"`
}

var errPreviewInput = errors.New("invalid preview source")

// Snapshot the base and key together. Only the configured download route
// receives the key. Manual redirects keep it out of Referer headers.
func previewURL(raw string, j *jackett.Client) (string, string, error) {
	if j == nil {
		return "", "", errPreviewInput
	}
	base, key := j.Endpoint()
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || u.RawPath != "" || strings.Contains(u.Path, "\\") {
		return "", "", errPreviewInput
	}
	endpoint, err := url.Parse(base)
	if err != nil || u.Scheme != endpoint.Scheme || !strings.EqualFold(u.Host, endpoint.Host) ||
		!strings.HasPrefix(path.Clean(u.Path), endpoint.Path+"/dl/") || path.Clean(u.Path) != strings.TrimSuffix(u.Path, "/") {
		return "", "", errPreviewInput
	}
	addr, ok := streamer.JackettAddrFromURL(base)
	q, err := url.ParseQuery(u.RawQuery)
	if !ok || err != nil || q.Has("apikey") {
		return "", "", errPreviewInput
	}
	if key != "" {
		q.Set("apikey", key)
	}
	u.RawQuery = q.Encode()
	return u.String(), addr, nil
}

func previewSource(ctx context.Context, body previewRequest, j *jackett.Client) (*torrentResolution, error) {
	if (body.URL == "") == (body.Magnet == "") || (body.PinHash != "" && body.URL == "") {
		return nil, errPreviewInput
	}
	if body.URL == "" {
		m, err := magnetResolution(body.Magnet)
		if err != nil {
			return nil, errPreviewInput
		}
		return m, nil
	}
	link, addr, err := previewURL(body.URL, j)
	if err != nil {
		return nil, err
	}
	res, failure := resolveTorrentToMagnet(ctx, newConvertClient([]string{addr}), link)
	if failure != nil {
		return nil, errors.New(errFetchFailed)
	}
	return res, nil
}

func resolvePreview(c *gin.Context, s FileResolver, j *jackett.Client, body previewRequest) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	res, err := previewSource(ctx, body, j)
	if errors.Is(err, errPreviewInput) {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, errPreviewInput.Error())
		return
	}
	if err != nil {
		httpshared.RespondErrorMessage(c, http.StatusBadGateway, errFetchFailed)
		return
	}
	// A Jackett URL may change between preview and confirmation. Cache the
	// exact metadata only after confirmation. Workers then use its pinned hash.
	if body.PinHash != "" && body.PinHash != res.infoHash {
		httpshared.RespondErrorMessage(c, http.StatusConflict, "source changed")
		return
	}
	var files []streamer.FileInfo
	if res.meta != nil {
		if res.info == nil || (body.PinHash != "" && s.SaveMetainfo(res.meta) != nil) {
			httpshared.RespondErrorMessage(c, http.StatusBadGateway, "metadata unavailable")
			return
		}
		files = streamer.PreviewFiles(res.info)
	} else {
		h, err := s.ResolveMetainfo(ctx, res.magnet)
		if err != nil || h.HexString() != res.infoHash {
			httpshared.RespondErrorMessage(c, http.StatusGatewayTimeout, "metadata unavailable")
			return
		}
		files = s.CachedFiles(h)
	}
	c.JSON(http.StatusOK, gin.H{"infoHash": res.infoHash, "name": res.name, "files": files})
}

// ResolveStreamFiles requests metadata only. Limit cold resolutions across
// previews to one preview's two workers to leave room for interactive streams.
func ResolveStreamFiles(s FileResolver, j *jackett.Client) gin.HandlerFunc {
	slots := make(chan struct{}, 2)
	return func(c *gin.Context) {
		var body previewRequest
		if c.ShouldBindJSON(&body) != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid input")
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			httpshared.RespondErrorMessage(c, http.StatusTooManyRequests, "metadata busy")
			return
		}
		resolvePreview(c, s, j, body)
	}
}
