package local

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	lb "github.com/lgldsilva/jackui/internal/local"
)

// Capture only immutable request identity. A queued job repeats the checks
// with its own context when it starts.
type localAccess struct {
	service  *access.Service
	userID   int
	username string
	viewed   string // the other account whose private folder an administrator opened
}

func callerAccess(c *gin.Context) localAccess {
	id, _, _ := auth.UserIDFromCtx(c)
	return localAccess{access.FromContext(c), id, userFromCtx(c), access.ViewedFolder(c)}
}

// folder names the per-user folder the request works in.
func (a localAccess) folder() string {
	if a.viewed != "" {
		return a.viewed
	}
	return a.username
}

func (a localAccess) owner(mount string) int {
	if a.service.Browser.IsUserSubpath(mount) {
		return a.userID
	}
	return 0
}

func (a localAccess) safe(mount, rel string) bool {
	b := a.service.Browser
	return a.userID > 0 && a.username != "" && b != nil &&
		access.SafePathOf(b, a.username, a.folder(), mount, rel)
}

type resource struct {
	mount, rel, action string
	tree               bool
}

func (a localAccess) allowed(ctx context.Context, r resource) bool {
	if a.service == nil {
		return true
	}
	if !a.safe(r.mount, r.rel) {
		return false
	}
	if a.viewed != "" {
		return a.service.Browser.IsPrivate(r.mount) // the guard already chose the route
	}
	check := a.service.Allowed
	if r.tree {
		check = a.service.AllowedTree
	}
	ok, err := check(ctx, a.userID, a.owner(r.mount), r.mount, r.rel, r.action, true)
	return err == nil && ok
}

func refuseResource(c *gin.Context) bool {
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "access denied", "permission": "resource"})
	return false
}

func requireResources(c *gin.Context, items ...resource) bool {
	a := callerAccess(c)
	for _, r := range items {
		if !a.allowed(c.Request.Context(), r) {
			return refuseResource(c)
		}
	}
	return true
}

func filterList(c *gin.Context, mount, rel string, entries []lb.Entry) ([]lb.Entry, bool) {
	a := callerAccess(c)
	if a.service == nil {
		return entries, true
	}
	if a.viewed == "" {
		var err error
		if entries, err = a.service.FilterLocal(c.Request.Context(), a.userID, a.owner(mount), mount, rel, entries); err != nil {
			return nil, refuseResource(c)
		}
	}
	out := entries[:0]
	for _, e := range entries {
		if a.safe(mount, e.Path) {
			out = append(out, e)
		}
	}
	return out, true
}

// Filter unscoped paths with one rules query. Readers of actual bytes
// (fingerprinting, cache, sidecars) also require play permission.
func filterTree(c *gin.Context, mount string, entries []lb.Entry, read bool) ([]lb.Entry, bool) {
	a := callerAccess(c)
	if a.service == nil {
		return entries, true
	}
	visible := entries
	if a.viewed == "" {
		var err error
		if visible, err = a.service.FilterTree(c.Request.Context(), a.userID, a.owner(mount), mount, entries); err != nil {
			return nil, refuseResource(c)
		}
	}
	out := make([]lb.Entry, 0, len(visible))
	for _, e := range visible {
		if (!read || e.IsPlayable) && a.safe(mount, e.Path) {
			out = append(out, e)
		}
	}
	return out, true
}

func (a localAccess) unscoped(mount, path string) (string, bool) {
	if a.service == nil || a.owner(mount) == 0 {
		return path, true
	}
	return strings.CutPrefix(path, a.folder()+"/")
}

// Browser.Walk includes the private prefix. Remove it for authorization,
// then restore it for callers which must resolve the returned paths.
func filterScopedReads(c *gin.Context, mount string, entries []lb.Entry) ([]lb.Entry, bool) {
	a := callerAccess(c)
	if a.service == nil {
		return entries, true
	}
	unscoped := make([]lb.Entry, 0, len(entries))
	for _, e := range entries {
		rel, ok := a.unscoped(mount, e.Path)
		if ok {
			e.Path, e.IsPlayable = rel, true
			unscoped = append(unscoped, e)
		}
	}
	out, ok := filterTree(c, mount, unscoped, true)
	for i := range out {
		out[i].Path = a.service.Browser.UserScopedPath(mount, out[i].Path, a.folder())
	}
	return out, ok
}

func filterSidecars(c *gin.Context, mount, video string, subs []localSidecarSub) ([]localSidecarSub, bool) {
	if access.FromContext(c) == nil {
		return subs, true
	}
	entries := make([]lb.Entry, 0, len(subs))
	for _, sub := range subs {
		entries = append(entries, lb.Entry{Name: sub.Name, Path: filepath.Join(filepath.Dir(video), sub.Name), IsPlayable: true})
	}
	visible, ok := filterTree(c, mount, entries, true)
	names := make(map[string]bool, len(visible))
	for _, e := range visible {
		names[e.Name] = true
	}
	out := subs[:0]
	for _, sub := range subs {
		if names[sub.Name] {
			out = append(out, sub)
		}
	}
	return out, ok
}

func batchPermissions(c *gin.Context, mount string, paths []string) (map[string]bool, bool) {
	if access.FromContext(c) == nil {
		return nil, true
	}
	entries := make([]lb.Entry, 0, len(paths))
	for _, p := range paths {
		entries = append(entries, lb.Entry{Path: p, IsPlayable: true})
	}
	visible, ok := filterTree(c, mount, entries, true)
	permitted := make(map[string]bool, len(visible))
	for _, e := range visible {
		permitted[e.Path] = true
	}
	return permitted, ok
}

func (a localAccess) allowMove(ctx context.Context, req moveEntryReq) bool {
	dst := joinRelPath(req.DstPath, filepath.Base(req.SrcPath))
	return a.allowed(ctx, resource{req.SrcMount, req.SrcPath, "move", true}) &&
		a.allowed(ctx, resource{req.DstMount, req.DstPath, "move", false}) &&
		a.allowed(ctx, resource{req.DstMount, dst, "move", true}) &&
		a.allowed(ctx, resource{req.DstMount, dst + ".partial", "move", false})
}

func (a localAccess) recheckMove(req moveEntryReq, src, dst string, original os.FileInfo) bool {
	if a.service == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Device sessions cannot enter the admin-only move handler.
	decision, err := a.service.ViewFor(ctx, a.userID, false)
	if err != nil || !decision.Active || !decision.Permissions[access.Files] || !decision.Permissions[access.Admin] || !a.allowMove(ctx, req) {
		return false
	}
	b := a.service.Browser
	current, err := b.ResolvePathFor(req.SrcMount, req.SrcPath, a.username)
	if err != nil || current != src {
		return false
	}
	st, err := os.Lstat(current)
	if err != nil || !os.SameFile(st, original) {
		return false
	}
	dir, err := b.ResolvePathFor(req.DstMount, req.DstPath, a.username)
	if err != nil || filepath.Join(dir, filepath.Base(src)) != dst {
		return false
	}
	_, err = os.Lstat(dst)
	return os.IsNotExist(err)
}

// HLS master, segment and metering lookups must agree even if an unrelated
// policy edit happens between requests. Authorization is checked per request.
func sessionMount(c *gin.Context, mount string) string {
	a := callerAccess(c)
	if a.service == nil {
		return mount
	}
	root, err := a.service.Browser.JoinPathFor(mount, "", a.folder())
	if err != nil {
		return "unavailable"
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s", a.owner(mount), mount, root)))
	return fmt.Sprintf("local-%x", sum)
}

// Persistent cache entries and automatic subtitle decisions also expire at a
// policy revision. Previous copies age out through the ordinary cache LRU.
func cacheMount(c *gin.Context, mount string) string {
	if access.FromContext(c) == nil {
		return mount
	}
	return fmt.Sprintf("%s-v%d", sessionMount(c, mount), c.GetInt64("access.version"))
}

// sourceID names the exact file behind a path, so a copy or a transcode made
// from it is never handed out for another file that later takes its place.
// Inode numbers are trusted on local disks only: FUSE and network mounts
// renumber them on remount, which would orphan every cached copy.
func sourceID(abs string, st os.FileInfo) string {
	id := fmt.Sprintf("%d-%d", st.Size(), st.ModTime().UnixNano())
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && !isRemoteFS(abs) {
		id += fmt.Sprintf("-%d-%d", sys.Dev, sys.Ino)
	}
	return id
}

// sourceMount keys a cached copy by its exact source. Without the access
// service the bare mount keeps the keys (and copies) from before the policy.
func sourceMount(c *gin.Context, mount, abs string, st os.FileInfo) string {
	if access.FromContext(c) == nil {
		return mount
	}
	return cacheMount(c, mount) + "-" + sourceID(abs, st)
}

// liveSourceMount is sourceMount for a caller that has not looked at the file
// yet. ok=false means the source is gone: nothing derived from it is served.
func liveSourceMount(c *gin.Context, mount, abs string) (string, bool) {
	if access.FromContext(c) == nil {
		return mount, true
	}
	st, err := os.Stat(abs)
	if err != nil || st.IsDir() {
		return "", false
	}
	return sourceMount(c, mount, abs, st), true
}

// hlsMount keys an HLS session by the caller's view of the mount and, with the
// service on, by the exact source: a playlist and its segments must come from
// the file that is at the path now. No policy version here (see sessionMount).
func hlsMount(c *gin.Context, mount, abs string, st os.FileInfo) string {
	key := sessionMount(c, mount)
	if access.FromContext(c) == nil {
		return key
	}
	return key + "-" + sourceID(abs, st)
}
