package access

import (
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/local"
)

const ctxViewed = "access.viewed"

// ViewedFolder is the account whose private folder this request opens, "" when
// it is the caller's own. Only the guard sets it.
func ViewedFolder(c *gin.Context) string { return c.GetString(ctxViewed) }

// SafePathOf is SafeLocalPath in the folder of another account, for a request
// with a ViewedFolder.
func SafePathOf(b *local.Browser, viewer, folder, mount, relativePath string) bool {
	return safePathOf(b, viewer, folder, mount, relativePath) == nil
}

// viewedRoutes read one mount named in the query. Whatever takes the mount from
// the body or from a hash stays out: the guard could not check it.
var viewedRoutes = []string{
	"/api/local/list", "/api/local/walk", "/api/local/file", "/api/local/thumb", "/api/local/transcode",
	"/api/local/transfer-status", "/api/local/play", "/api/local/probe", "/api/local/sidecars",
	"/api/local/sidecar", "/api/local/subtrack", "/api/local/audio/meta", "/api/local/audio/cover",
	"/api/local/hls/index.m3u8", "/api/local/hls/seg",
}

// opensFolderOf: an administrator may read any user's folder of a private Drive
// mount. Every other per-user folder stays personal, theirs included.
func (s *Service) opensFolderOf(c *gin.Context, d Decision, route string) bool {
	read := c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead
	listed := slices.Contains(viewedRoutes, route) || strings.HasPrefix(route, "/api/preview/")
	return read && listed && d.Permissions[Admin] && s.Browser != nil && s.Browser.IsPrivate(c.Query("mount"))
}
