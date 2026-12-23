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
	"github.com/lgldsilva/jackui/internal/downloadpurge"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/streamer"
)

var (
	errMountDenied  = errors.New("access denied to this mount")
	errMountNotOurs = errors.New("this mount cannot be modified")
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
	policy         *access.Service // nil: there is none to consult
	who            localAccess     // with a service only while the policy is active
	role           bool            // administrator by the token, for when it is not
	admin          bool
	device, reveal bool

	allowed bool                       // of what Refresh read last
	hidden  map[string]map[string]bool // by mount
	reals   map[string]string
}

var _ downloadpurge.Rule = (*DeleteRule)(nil)

// NewDeleteRule captures the caller of c. The policy is asked by the rule itself:
// one activated after the request was accepted counts too.
func NewDeleteRule(c *gin.Context, b *lb.Browser, s *streamer.Streamer, policy *access.Service) *DeleteRule {
	claims, _ := auth.ClaimsFromCtx(c)
	who := callerAccess(c)
	if policy == nil {
		policy = who.service
	}
	return &DeleteRule{b: b, s: s, policy: policy, who: who, reveal: middleware.IsRevealHidden(c),
		role:   claims != nil && claims.Role == auth.RoleAdmin,
		device: claims != nil && claims.AMR == auth.AMRDevice}
}

// Refresh reads the caller's permissions, and forgets the rest. It answers false when
// the caller could not ask for the removal any more: the account was disabled.
func (r *DeleteRule) Refresh(ctx context.Context) bool {
	r.hidden, r.reals = map[string]map[string]bool{}, map[string]string{}
	r.admin, r.allowed = r.role, true
	if r.policy == nil || r.who.userID == 0 {
		return true
	}
	ctx, cancel := ruleCtx(ctx)
	defer cancel()
	// ViewFor reads the database: the service's own copy may be seconds old.
	view, err := r.policy.ViewFor(ctx, r.who.userID, r.device)
	switch {
	case err != nil:
		r.allowed = false
	case view.Active:
		r.who.service = r.policy
		r.allowed, r.admin = view.Permissions[access.Files], view.Permissions[access.Admin]
	default:
		// The role may have changed since the token was made: the lower of both counts.
		r.who.service = nil
		r.admin = r.role && view.Role == auth.RoleAdmin
		r.allowed = view.Permissions[access.Files]
	}
	return err == nil && view.Permissions[access.Downloads]
}

func ruleCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 10*time.Second)
}

// RootOf returns the folder the caller sees as the root of the mount holding path,
// when the caller may delete path. The innermost mount decides, so one with its
// own audience is not reached through another that contains it.
func (r *DeleteRule) RootOf(ctx context.Context, path string) (string, downloadpurge.Place) {
	if !r.allowed {
		return "", downloadpurge.Denied
	}
	holding := innermost(r.b.Config(), path)
	if len(holding) == 0 {
		if r.reachesMount(path) {
			return "", downloadpurge.Denied
		}
		return "", downloadpurge.Unmounted
	}
	ctx, cancel := ruleCtx(ctx)
	defer cancel()
	for _, m := range holding {
		if root, ok := r.rootIn(ctx, m, path); ok && !r.crossesMount(root, path) {
			return root, downloadpurge.Allowed
		}
	}
	return "", downloadpurge.Denied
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

// reachesMount reports whether path, in no mount by its name, is one or is in one
// under another name: the caller goes there through the mount or not at all.
func (r *DeleteRule) reachesMount(path string) bool {
	real := filepath.Join(r.realOf(filepath.Dir(path)), filepath.Base(path))
	for _, m := range r.b.Config() {
		mount := r.realOf(m.Path)
		if mount == real || withinBase(mount, real) {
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
