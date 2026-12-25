package access

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"syscall"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
)

// Only the two progress handlers are allowed past the legacy guest mutation
// guard. They derive the owner from the authenticated session.
func resumeRoute(method, route string) bool {
	return method == "PUT" && route == "/api/library/progress" || method == "PATCH" && route == "/api/library/:id"
}

func (s *Service) guardResource(c *gin.Context, claims *auth.Claims, d Decision, key string) bool {
	route := routeOf(c)
	if resumeRoute(c.Request.Method, route) {
		c.Set("auth.guestResume", true)
	}
	// A server admin is not the owner of other users' private data. Until a
	// support session exists the normal routes operate as personal routes.
	if d.Role == auth.RoleAdmin && (personalRoute(route) || key == Downloads) {
		narrowClaims(c, claims, auth.RoleUser)
	}
	// A watched response asks about its torrent on every recheck; anything
	// else is asked once, before a mount in the same request can speak for it.
	torrent := torrentOf(c, route, key)
	watched := route == "/api/events" || route == "/api/search/stream" || key == Play && strings.HasPrefix(route, "/api/stream/") && c.Request.Method == "GET"
	export := exportsFile(c, route)
	if export && !d.Permissions[Export] {
		return false
	}
	watched = watched || route == publicationFileRoute
	if !watched && !s.torrentPermitted(c.Request.Context(), claims.UserID, d.Permissions, torrent) {
		return false
	}
	if (strings.HasPrefix(route, "/api/local/") || strings.HasPrefix(route, "/api/preview/")) && s.RelayLocal != nil && s.RelayLocal(c) {
		return true
	}
	switch {
	case strings.HasPrefix(route, "/api/local/"), strings.HasPrefix(route, "/api/preview/") && c.Query("mount") != "":
		return s.guardLocal(c, claims, d, key)
	case watched:
		return s.watchOperation(c, claims, d, watchScope{key: key, torrent: torrent, export: export})
	case unscopedDestination(route):
		return s.unscopedAllowed(c.Request.Context(), claims.UserID, route)
	}
	return true
}

// unscopedAllowed: no folder rule can be applied to these routes, so an account
// that has any is kept out; the moving ones also keep out whoever shares.
func (s *Service) unscopedAllowed(ctx context.Context, uid int, route string) bool {
	limited := s.Restricted
	if movesFiles(route) {
		limited = s.HasRules
	}
	restricted, err := limited(ctx, uid)
	return err == nil && !restricted
}

// These handlers accept a destination or a linked download instead of an
// authorized mount/path pair. Avoid reaching a restricted file by another API.
// (Destination browsing is not one: its handler asks the destination check,
// which admits only the account's private roots.)
func unscopedDestination(route string) bool {
	switch route {
	case "/api/downloads/link", "/api/downloads/dedup-check", "/api/publication/direct":
		return true
	}
	return strings.HasPrefix(route, "/api/publication/direct/") || movesFiles(route)
}

// movesFiles: the download promotion routes, which move files out of where
// they are.
func movesFiles(route string) bool {
	return strings.HasPrefix(route, "/api/promote/") || (strings.HasPrefix(route, "/api/downloads/") && strings.Contains(route, "/promote"))
}

func personalRoute(route string) bool {
	for _, prefix := range []string{"/api/library", "/api/history", "/api/playlists", "/api/watchlists", "/api/stream/favorite", "/api/stream/favorites", "/api/recommendations", "/api/stats"} {
		if route == prefix || strings.HasPrefix(route, prefix+"/") {
			return true
		}
	}
	return false
}

// watchScope is what an open response keeps being allowed for.
type watchScope struct {
	key     string
	torrent string // "" when the response reads no torrent
	export  bool   // the response hands out a file to keep
}

const publicationFileRoute = "/api/publication/intents/:id/file"

// exportsFile: a request that hands out a finished file to keep needs the
// export permission besides the one its route is classified under.
func exportsFile(c *gin.Context, route string) bool {
	switch route {
	case publicationFileRoute, "/api/publication/intents/:id/google":
		return true
	case "/api/stream/:hash/:file":
		return c.Request.Method == http.MethodGet && c.Query("download") == "1"
	}
	return false
}

func (s *Service) watchOperation(c *gin.Context, claims *auth.Claims, d Decision, w watchScope) bool {
	key := w.key
	// Subscriptions are tied to their original scope. A new policy requires
	// a reconnect, including when the account is demoted mid-stream.
	return WatchPlayback(c, func(ctx context.Context) bool {
		state, err := readState(ctx, s.DB)
		if err != nil || state != d.State {
			return false
		}
		sub, err := loadSubject(ctx, s.DB, claims.UserID)
		if err != nil || !isActive(sub.subject.Status) {
			return false
		}
		sub.subject.Device = claims.AMR == auth.AMRDevice
		perms := Effective(sub.subject, true)
		if perms[Admin] != d.Permissions[Admin] || key != Self && !perms[key] || w.export && !perms[Export] {
			return false
		}
		return s.torrentPermitted(ctx, claims.UserID, perms, w.torrent)
	})
}

func (s *Service) guardLocal(c *gin.Context, claims *auth.Claims, d Decision, key string) bool {
	route := routeOf(c)
	target := c.Query("user")
	if target == claims.Username {
		target = ""
	}
	if target != "" && !s.opensFolderOf(c, d, route) {
		return false
	}
	c.Header("Cache-Control", "private, no-store")
	if strings.HasPrefix(route, "/api/local/promote") {
		restricted, err := s.HasRules(c.Request.Context(), claims.UserID)
		return err == nil && !restricted
	}
	mount, rel := c.Query("mount"), c.Query("path")
	if mount == "" {
		return true
	} // body requests are checked at bind time
	action, tree := localAction(route, c.Request.Method)
	req := localDecision{claims: claims, viewed: target, mount: mount, path: rel, action: action, tree: tree}
	if target != "" {
		c.Set(ctxViewed, target)
	}
	if route == "/api/local/file" && c.Request.Method == "GET" && c.Query("download") == "1" {
		req.export = true
		c.Header("Content-Disposition", "attachment")
	}
	if c.Request.Method == http.MethodGet && action == Play {
		return s.watchLocal(c, req, key)
	}
	return s.localAllowed(c.Request.Context(), req)
}

// statGrace is how many consecutive rechecks may fail to read the source
// before a stream is cut: a remote mount hiccup is not a revocation.
const statGrace = 5

func (s *Service) watchLocal(c *gin.Context, r localDecision, key string) bool {
	if s.Browser == nil {
		return false
	}
	var original os.FileInfo
	misses := 0
	return WatchPlayback(c, func(ctx context.Context) bool {
		view, err := s.ViewFor(ctx, r.claims.UserID, r.claims.AMR == auth.AMRDevice)
		if err != nil || !view.Active || !view.Permissions[key] || !view.Permissions[Play] || (r.export && !view.Permissions[Export]) || (r.viewed != "" && !view.Permissions[Admin]) {
			return false
		}
		// Permissions and rules come from the database and are never forgiven;
		// only the disk below may be given the benefit of the doubt.
		if !s.localRules(ctx, r) {
			return false
		}
		abs, info, err := s.sourceInfo(r, original == nil)
		if err != nil {
			misses++
			return original != nil && errors.Is(err, errUnreadable) && misses <= statGrace
		}
		misses = 0
		if original == nil {
			original = info
		}
		return s.sameSource(abs, original, info)
	})
}

// sourceInfo inspects the file behind a local decision. errUnreadable means
// the mount could not be asked; any other error is a refusal.
func (s *Service) sourceInfo(r localDecision, first bool) (string, os.FileInfo, error) {
	if err := safePathOf(s.Browser, r.claims.Username, r.folder(), r.mount, r.path); err != nil {
		return "", nil, err
	}
	// The first answer goes through the resolution the handler opens with;
	// a recheck only needs the name, proven free of links just above.
	resolve := s.Browser.JoinPathFor
	if first {
		resolve = s.Browser.ResolvePathFor
	}
	abs, err := resolve(r.mount, r.path, r.folder())
	if err != nil {
		return "", nil, errUnsafePath
	}
	info, err := lstat(abs)
	switch {
	case err == nil && info.Mode().IsRegular():
		return abs, info, nil
	case err == nil || errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
		return "", nil, fs.ErrNotExist
	}
	return "", nil, errUnreadable
}

// sameSource reports whether now is still the file first served. Inode numbers
// are trusted on local disks only: FUSE and network mounts may renumber a file
// that did not change.
func (s *Service) sameSource(abs string, first, now os.FileInfo) bool {
	if !now.ModTime().Equal(first.ModTime()) || now.Size() != first.Size() {
		return false
	}
	return os.SameFile(first, now) || (s.RemoteFS != nil && s.RemoteFS(abs))
}

type localDecision struct {
	claims              *auth.Claims
	viewed              string // the other account whose private folder an administrator opens
	mount, path, action string
	tree, export        bool
}

func (r localDecision) folder() string {
	if r.viewed != "" {
		return r.viewed
	}
	return r.claims.Username
}

func (s *Service) localAllowed(ctx context.Context, r localDecision) bool {
	return safePathOf(s.Browser, r.claims.Username, r.folder(), r.mount, r.path) == nil && s.localRules(ctx, r)
}

// localRules is the database half of a local decision: the folder rules.
func (s *Service) localRules(ctx context.Context, r localDecision) bool {
	if r.viewed != "" {
		return s.Browser.IsPrivate(r.mount) // folder rules are about shared areas and one's own
	}
	owner := 0
	if s.Browser.IsUserSubpath(r.mount) {
		owner = r.claims.UserID
	}
	if r.export {
		ok, err := s.Allowed(ctx, r.claims.UserID, owner, r.mount, r.path, Export, true)
		if err != nil || !ok {
			return false
		}
	}
	check := s.Allowed
	if r.tree {
		check = s.AllowedTree
	}
	ok, err := check(ctx, r.claims.UserID, owner, r.mount, r.path, r.action, true)
	return err == nil && ok
}

func localAction(route, method string) (string, bool) {
	switch route {
	case "/api/local/file":
		if method == "DELETE" {
			return "delete", true
		}
	case "/api/local/clean-empty":
		return "delete", true
	case "/api/local/upload":
		return "upload", false
	case "/api/local/list", "/api/local/walk", "/api/local/duplicates", "/api/local/hidden":
		return "list", false
	case "/api/local/cache":
		if method == "DELETE" {
			return "delete", false
		}
	}
	return Play, false
}

// RPCAllowed caps the whole Transmission session at the intersection of
// queue and torrent access. RPC includes moves outside the local browser,
// so it cannot safely serve users with folder constraints yet.
func (s *Service) RPCAllowed(ctx context.Context, uid int, admin bool) (bool, bool) {
	state, err := readState(ctx, s.DB)
	if err != nil {
		return false, false
	}
	if !state.Active {
		return true, admin
	}
	view, err := s.ViewFor(ctx, uid, false)
	if err != nil || !view.Active || !view.Permissions[Downloads] || !view.Permissions[Stream] || !view.Permissions[Files] {
		return false, false
	}
	restricted, err := s.HasRules(ctx, uid)
	if err != nil || restricted {
		return false, false
	}
	return true, admin && view.Permissions[Admin]
}
