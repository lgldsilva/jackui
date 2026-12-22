package local

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/config"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/streamer"
)

var (
	errMountDenied     = errors.New("access denied to this mount")
	errMountNotOurs    = errors.New("this mount cannot be modified")
	deleteRuleLifetime = time.Second // how old the permissions a file is judged by may be
)

// deleter is who deletes: scope is whose folder of a per-user mount it is about.
type deleter struct {
	username, scope string
	admin           bool
}

// deletablePath is the rule for deleting something of a mount for good: who may,
// and where path really is.
func deletablePath(b *lb.Browser, who deleter, mount, path string) (string, error) {
	switch {
	case !b.UserCanAccess(who.username, mount):
		return "", errMountDenied
	case !mayModifyMount(who.admin, mount):
		return "", errMountNotOurs
	}
	return resolveDeletablePath(b, mount, b.UserScopedPath(mount, path, who.scope))
}

func mayModifyMount(admin bool, mount string) bool {
	return admin || strings.ToLower(mount) == mountMeusDownloads
}

// DeleteRule tells, for work that outlives its request, whether the caller could
// delete a file through DELETE /api/local/file: the same permissions, folder
// rules and hidden folders. It is used by one goroutine.
type DeleteRule struct {
	b              *lb.Browser
	s              *streamer.Streamer
	who            localAccess
	admin          bool // by the token; the access policy decides when it is active
	device, reveal bool

	read   time.Time // of the two below
	active bool
	hidden map[string]map[string]bool // by mount
	reals  map[string]string
}

// NewDeleteRule captures the caller of c.
func NewDeleteRule(c *gin.Context, b *lb.Browser, s *streamer.Streamer) *DeleteRule {
	claims, _ := auth.ClaimsFromCtx(c)
	return &DeleteRule{b: b, s: s, who: callerAccess(c), reveal: middleware.IsRevealHidden(c), active: true,
		admin:  claims != nil && claims.Role == auth.RoleAdmin,
		device: claims != nil && claims.AMR == auth.AMRDevice, reals: map[string]string{}}
}

// RootOf returns the folder the caller sees as the root of the mount holding path,
// when the caller may delete path. The innermost mount decides, so one with its
// own audience is not reached through another that contains it.
func (r *DeleteRule) RootOf(path string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !r.refresh(ctx) {
		return "", false
	}
	for _, m := range innermost(r.b.Config(), path) {
		if root, ok := r.rootIn(ctx, m, path); ok {
			return root, !r.crossesMount(root, path)
		}
	}
	return "", false
}

func (r *DeleteRule) rootIn(ctx context.Context, m config.ExternalMount, path string) (string, bool) {
	root, err := r.b.JoinPathFor(m.Name, "", r.who.username)
	if err != nil || (m.UserSubpath && isSymlink(root)) {
		return "", false
	}
	if !withinBase(root, path) {
		return "", false
	}
	rel, _ := filepath.Rel(root, path)
	if r.isHidden(ctx, m.Name, rel) || !r.who.allowed(ctx, resource{m.Name, rel, "delete", true}) {
		return "", false
	}
	abs, err := deletablePath(r.b, deleter{r.who.username, r.who.username, r.admin}, m.Name, rel)
	if err != nil && !os.IsNotExist(err) {
		return "", false
	}
	return root, err != nil || abs == path
}

// refresh reads the caller's permissions again once they are old; false when the
// caller may no longer manage files.
func (r *DeleteRule) refresh(ctx context.Context) bool {
	if time.Since(r.read) < deleteRuleLifetime {
		return r.active
	}
	r.read, r.hidden = time.Now(), map[string]map[string]bool{}
	if r.who.service == nil {
		return r.active
	}
	view, err := r.who.service.ViewFor(ctx, r.who.userID, r.device)
	r.active = err == nil && view.Active && view.Permissions[access.Files]
	r.admin = r.active && view.Permissions[access.Admin]
	return r.active
}

func (r *DeleteRule) isHidden(ctx context.Context, mount, rel string) bool {
	set, known := r.hidden[mount]
	if !known {
		var err error
		if set, err = hiddenPaths(ctx, r.s, r.reveal, r.who.userID, mount); err != nil {
			return true
		}
		r.hidden[mount] = set
	}
	return localPathHidden(rel, set)
}

// crossesMount reports whether path, with root's symlinks resolved, is in a mount
// configured below root under another name.
func (r *DeleteRule) crossesMount(root, path string) bool {
	real := r.realOf(root)
	rel, _ := filepath.Rel(root, path)
	for _, m := range r.b.Config() {
		inner := r.realOf(m.Path)
		if withinBase(real, inner) && withinBase(inner, filepath.Join(real, rel)) {
			return true
		}
	}
	return false
}

func (r *DeleteRule) realOf(dir string) string {
	if real, ok := r.reals[dir]; ok {
		return real
	}
	real := filepath.Clean(dir)
	if _, err := boundedfs.Default.Stat(real); err == nil { // it may hang
		if resolved, err := filepath.EvalSymlinks(real); err == nil {
			real = resolved
		}
	}
	r.reals[dir] = real
	return real
}

func isSymlink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

// innermost returns the mounts of the longest path that holds path.
func innermost(mounts []config.ExternalMount, path string) (out []config.ExternalMount) {
	best := ""
	for _, m := range mounts {
		dir := filepath.Clean(m.Path)
		if !withinBase(dir, path) || len(dir) < len(best) {
			continue
		}
		if len(dir) > len(best) {
			best, out = dir, nil
		}
		out = append(out, m)
	}
	return out
}
