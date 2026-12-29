package local

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// normLocalRel canonicalises a mount-relative path the SAME way Browser.ResolvePath
// does (filepath.Clean of "/"+p, then drop the leading slash). Without this the
// curtain gate compared the raw `?path=` while the resolver cleaned it, so a
// deep-link like `?path=./secret` (or `.//secret`) slipped past IsLocalPathHidden
// yet still resolved into the hidden folder.
func normLocalRel(p string) string {
	clean := filepath.Clean("/" + p)
	return strings.TrimPrefix(clean, "/")
}

// hiddenLocalSet returns the set of paths (within mount) the user has hidden, or
// nil when the request opened the curtain / favourites is unavailable. Keyed by
// the user-facing (post StripUserScope) relative path, matching lb.Entry.Path.
func hiddenLocalSet(c *gin.Context, s *streamer.Streamer, userID int, mount string) map[string]bool {
	set, _ := hiddenLocalSetErr(c, s, userID, mount)
	return set
}

// hiddenLocalSetErr is hiddenLocalSet that also reports a failed read. The read
// runs on a ctx detached from the request: whether the curtain holds must not
// depend on the client staying connected (a cancelled read used to read as
// "nothing hidden").
func hiddenLocalSetErr(c *gin.Context, s *streamer.Streamer, userID int, mount string) (map[string]bool, error) {
	ctx, cancel := httpshared.DetachedCtx(c.Request.Context())
	defer cancel()
	return hiddenPaths(ctx, s, middleware.IsRevealHidden(c), userID, mount)
}

// hiddenPaths is the hidden set for a caller whose curtain is open or not.
func hiddenPaths(ctx context.Context, s *streamer.Streamer, reveal bool, userID int, mount string) (map[string]bool, error) {
	if reveal || s == nil || s.Favorites() == nil {
		return nil, nil
	}
	paths, err := s.Favorites().HiddenLocalPaths(ctx, userID)
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, p := range paths {
		if p.Mount == mount {
			if k := normLocalRel(p.Path); k != "" {
				set[k] = true
			}
		}
	}
	if len(set) == 0 {
		return nil, nil
	}
	return set, nil
}

// dropHiddenLocalEntries removes entries whose path the user has hidden. A
// nil/empty set returns the list untouched.
func dropHiddenLocalEntries(entries []lb.Entry, hidden map[string]bool) []lb.Entry {
	if len(hidden) == 0 {
		return entries
	}
	out := entries[:0]
	for _, e := range entries {
		if !hidden[e.Path] {
			out = append(out, e)
		}
	}
	return out
}

// filterHiddenLocalTree drops walk/duplicates/cache results that sit under a
// hidden folder (ancestor walk). Shallow list uses exact-match dropHiddenLocalEntries
// (siblings only); recursive APIs must use this so a closed curtain cannot leak
// paths under a hidden subfolder of an allowed parent.
func filterHiddenLocalTree(c *gin.Context, s *streamer.Streamer, mount string, entries []lb.Entry) []lb.Entry {
	userID, _, _ := auth.UserIDFromCtx(c)
	set := hiddenLocalSet(c, s, userID, mount)
	if len(set) == 0 {
		return entries
	}
	out := entries[:0]
	for _, e := range entries {
		if !localPathHidden(e.Path, set) {
			out = append(out, e)
		}
	}
	return out
}

// filterHiddenLocalScoped is filterHiddenLocalTree for callers that RESOLVE the
// surviving entries on the server afterwards (duplicates fingerprint, folder
// pre-cache). Those entries must keep their full mount-root-relative Path so the
// later ResolvePath still lands on the real file; on a UserSubpath mount the
// per-user prefix is only stripped to build the comparison key against the
// user-scoped hidden set — never off the entry itself. Passing StripUserScope'd
// entries straight into ResolvePath (empty user) resolved `<mount>/<rel>` instead
// of `<mount>/<user>/<rel>`, so duplicates always found 0 and folder-cache primed
// the wrong path/key.
func filterHiddenLocalScoped(c *gin.Context, s *streamer.Streamer, b *lb.Browser, mount, username string, entries []lb.Entry) []lb.Entry {
	userID, _, _ := auth.UserIDFromCtx(c)
	set := hiddenLocalSet(c, s, userID, mount)
	if len(set) == 0 {
		return entries
	}
	prefix := userFolder(b, mount, username)
	out := entries[:0]
	for _, e := range entries {
		if !localPathHidden(strings.TrimPrefix(e.Path, prefix), set) {
			out = append(out, e)
		}
	}
	return out
}

// userFolder is what a path of the user's starts with on a mount that gives each
// user a folder, "" on the others.
func userFolder(b *lb.Browser, mount, username string) string {
	if b.IsUserSubpath(mount) && username != "" {
		return username + "/"
	}
	return ""
}

// localPathHidden reports whether `path` — or any ancestor folder of it — is in
// the user's hidden set. The ancestor walk means a file deep-linked inside a
// hidden folder is treated as hidden too, not just an exactly-hidden entry.
func localPathHidden(path string, hidden map[string]bool) bool {
	if len(hidden) == 0 {
		return false
	}
	p := normLocalRel(path)
	for p != "" {
		if hidden[p] {
			return true
		}
		i := strings.LastIndex(p, "/")
		if i < 0 {
			break
		}
		p = p[:i]
	}
	return false
}

// IsLocalPathHidden reports whether (mount, path) sits behind the user's hidden
// curtain for this request (reveal open ⇒ always false). Empty mount/path is
// never hidden — callers that require those params still return their own 400.
func IsLocalPathHidden(c *gin.Context, s *streamer.Streamer, mount, path string) bool {
	if mount == "" || path == "" {
		return false
	}
	userID, _, _ := auth.UserIDFromCtx(c)
	set, err := hiddenLocalSetErr(c, s, userID, mount)
	if err != nil {
		// Fail CLOSED: this feeds the gate in front of every local resolve and
		// mutation, so an unanswerable "is it hidden?" is treated as hidden.
		return true
	}
	return localPathHidden(path, set)
}

// AbortIfLocalPathHidden writes 404 and returns true when the path is hidden
// under a closed curtain. Handlers with JSON bodies (no query mount/path) call
// this after binding. Prefer LocalHiddenGate middleware for query-based routes.
func AbortIfLocalPathHidden(c *gin.Context, s *streamer.Streamer, mount, path string) bool {
	if !IsLocalPathHidden(c, s, mount, path) {
		return false
	}
	c.Abort()
	httpshared.RespondErrorMessage(c, http.StatusNotFound, httpshared.ErrFileNotFound)
	return true
}

// LocalHiddenGate refuses to resolve a local (mount,path) the user has hidden
// while the reveal curtain is closed. Covers deep-link browse (?path= into a
// hidden folder), media URLs (/file, /hls, /thumb, …), and any other query-based
// local route. Path empty (e.g. list of mount root) passes through — only the
// current path is gated; child filtering stays in LocalList via
// dropHiddenLocalEntries. Returns 404 (not 403) so a hidden path is
// indistinguishable from a missing one. Curtain open ⇒ no-op.
func LocalHiddenGate(s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		mount := c.Query("mount")
		path := c.Query("path")
		if hash := c.Param("hash"); hash != "" { // subtitles/auto/:hash/:file
			if m, p, ok := DecodeLocalPseudoHash(hash); ok {
				mount, path = m, p
			}
		}
		if AbortIfLocalPathHidden(c, s, mount, path) {
			return
		}
		c.Next()
	}
}

// LocalSetHidden handles POST /api/local/hidden — marks (or unmarks) a local
// (mount, path) as hidden for the current user. Body: {mount, path, hidden}.
func LocalSetHidden(b *lb.Browser, s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Mount  string `json:"mount"`
			Path   string `json:"path"`
			Hidden bool   `json:"hidden"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.Mount == "" || req.Path == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrMissingMountOrPathParam)
			return
		}
		// A root-like path is ignored by every curtain reader; refuse to store
		// it (unhide stays allowed to clean up legacy rows).
		if req.Hidden && normLocalRel(req.Path) == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "cannot hide a mount root")
			return
		}
		if !CheckMountAccess(b, c, req.Mount) || !requireResources(c, resource{req.Mount, req.Path, "list", false}) {
			return
		}
		favs := s.Favorites()
		if favs == nil {
			httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, streamer.ErrFavoritesUnavail)
			return
		}
		userID, _, _ := auth.UserIDFromCtx(c)
		// Detached: hiding/unhiding is a privacy toggle, so it must land even if
		// the client drops the connection right after sending it.
		wctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		if err := favs.SetLocalPathHidden(wctx, userID, req.Mount, req.Path, req.Hidden); err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"mount": req.Mount, "path": req.Path, "hidden": req.Hidden})
	}
}

// listableHidden drops the hidden entries the caller may not list.
func listableHidden(c *gin.Context, paths []streamer.HiddenLocalPath) []streamer.HiddenLocalPath {
	a := callerAccess(c)
	if a.service == nil {
		return paths
	}
	out := paths[:0]
	for _, p := range paths {
		if a.allowed(c.Request.Context(), resource{p.Mount, p.Path, "list", false}) {
			out = append(out, p)
		}
	}
	return out
}

// LocalListHidden handles GET /api/local/hidden — the user's hidden local paths,
// for the UI to mark/indicate them when the curtain is open.
func LocalListHidden(s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		favs := s.Favorites()
		if favs == nil {
			c.JSON(http.StatusOK, []streamer.HiddenLocalPath{})
			return
		}
		userID, _, _ := auth.UserIDFromCtx(c)
		paths, err := favs.HiddenLocalPaths(c.Request.Context(), userID)
		if err != nil {
			if httpshared.AbortIfClientGone(c, err) {
				return
			}
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		paths = listableHidden(c, paths)
		if paths == nil {
			paths = []streamer.HiddenLocalPath{}
		}
		c.JSON(http.StatusOK, paths)
	}
}
