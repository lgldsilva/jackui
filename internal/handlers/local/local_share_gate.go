package local

import (
	"errors"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/vault"
)

// Share error codes returned to clients (contracts/api.md).
const (
	codeShareOwnerOnly       = "share_owner_only"
	codeShareReadOnly        = "share_read_only"
	codeShareNotEncrypted    = "share_target_not_encrypted"
	codeShareNotPerUser      = "share_target_not_per_user"
	codeShareTargetMissing   = "share_target_missing"
	codeShareRecipientDenied = "share_recipient_not_allowed"
)

// Context keys. shareOwnerKey is set ONLY after a share decision allowed the
// request; scopeUser honours nothing else from a non-admin.
const (
	shareOwnerKey   = "local.shareOwner"
	sharePendingKey = "local.sharePending"
)

// shareWriteRoutes are the mutating routes a write share may reach. Their
// target travels in the JSON/multipart body, so the gate only marks the request
// pending and the handler authorizes every path it is about to touch
// (authorizeSharedWrite). Every other mutating route stays owner-only.
var shareWriteRoutes = map[string]bool{
	"/api/local/mkdir":  true,
	"/api/local/rename": true,
	"/api/local/text":   true,
	"/api/local/upload": true,
}

// shareReadRoutes are the reads a recipient may make on a share: each one
// takes its target from ?mount=&path= — exactly what the gate decides on. A
// read that names its target any other way (e.g. a pseudo-hash in the URL)
// must not be listed here: it stays owner-only.
var shareReadRoutes = map[string]bool{
	"/api/local/list": true, "/api/local/file": true, "/api/local/transfer-status": true,
	"/api/local/cache/status": true, "/api/local/thumb": true, "/api/local/transcode": true,
	"/api/local/duplicates": true, "/api/local/walk": true, "/api/local/play": true,
	"/api/local/audio/meta": true, "/api/local/audio/cover": true, "/api/local/probe": true,
	"/api/local/sidecars": true, "/api/local/sidecar": true, "/api/local/subtrack": true,
	"/api/local/subtitles/auto": true, "/api/local/hls/index.m3u8": true, "/api/local/hls/seg": true,
	"/api/preview/archive": true, "/api/preview/archive/entry": true, "/api/preview/comic": true,
	"/api/preview/comic/page": true, "/api/preview/epub": true, "/api/preview/epub/chapter": true,
	"/api/preview/epub/res": true,
}

// pendingShare is what the gate hands a write handler.
type pendingShare struct {
	owner  string
	shares *Shares
}

// Gate authorizes ?user=<owner> on the local routes. A request without it, or
// naming the caller, passes untouched. An admin keeps the existing "view as
// user" override (audited on encrypted mounts). A non-admin gets the owner's
// subtree only through an active share covering the requested item: reads are
// decided here from ?mount=&path=, the write routes above are decided by the
// handler once the body is bound, and everything else is refused as
// owner-only. Requests without authentication (auth disabled) pass: there is
// no identity to share with and scopeUser ignores ?user= for them.
func (s *Shares) Gate() gin.HandlerFunc {
	return func(c *gin.Context) {
		owner := c.Query("user")
		claims, authed := auth.ClaimsFromCtx(c)
		if owner == "" || !authed || owner == claims.Username {
			c.Next()
			return
		}
		if claims.Role == auth.RoleAdmin {
			s.auditAdmin(c, claims, owner)
			c.Next()
			return
		}
		s.gateNonAdmin(c, owner)
	}
}

// gateNonAdmin applies the share decision for a non-admin naming another
// user's subtree.
func (s *Shares) gateNonAdmin(c *gin.Context, owner string) {
	switch {
	case (c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead) && shareReadRoutes[c.FullPath()]:
		if s.authorize(c, shareTarget{mount: c.Query("mount"), owner: owner, rel: c.Query("path")}) {
			c.Next()
		}
	case shareWriteRoutes[c.FullPath()]:
		c.Set(sharePendingKey, pendingShare{owner: owner, shares: s})
		c.Next()
	default:
		httpshared.RespondErrorMessage(c, http.StatusForbidden, codeShareOwnerOnly)
		c.Abort()
	}
}

// authorizeSharedWrite is called by the write routes after binding their
// body. Without a pending share it allows (the request is on the caller's own
// space). With one, every path must be covered by a write share; on success
// the owner becomes the request's scope user.
func authorizeSharedWrite(c *gin.Context, mount string, paths ...string) bool {
	v, ok := c.Get(sharePendingKey)
	if !ok {
		return true
	}
	p := v.(pendingShare)
	for _, rel := range paths {
		if !p.shares.authorize(c, shareTarget{mount: mount, owner: p.owner, rel: rel, write: true}) {
			return false
		}
	}
	return true
}

// authorize decides one (mount, owner, path) for the caller and answers the
// refusal itself. A target that does not exist yet (mkdir, upload, a new text
// file, a rename destination) is decided on its parent directory.
func (s *Shares) authorize(c *gin.Context, t shareTarget) bool {
	rights, err := s.rightsFor(c, t)
	switch {
	case err != nil || rights == vault.Deny:
		// 404, not 403: a recipient must not learn what exists outside a grant.
		httpshared.RespondErrorMessage(c, http.StatusNotFound, errFileOrDirNotFound)
	case t.write && !rights.AllowsWrite():
		httpshared.RespondErrorMessage(c, http.StatusForbidden, codeShareReadOnly)
	default:
		c.Set(shareOwnerKey, t.owner)
		return true
	}
	c.Abort()
	return false
}

// shareTarget is one item a non-owner asks for: rel is owner-relative.
type shareTarget struct {
	mount, owner, rel string
	write             bool
}

// rightsFor loads the identity and the caller's shares and runs vault.Decide.
func (s *Shares) rightsFor(c *gin.Context, t shareTarget) (vault.Rights, error) {
	ctx := c.Request.Context()
	m, ok := s.perUserEncryptedMount(t.mount)
	if !ok || s.Store == nil {
		return vault.Deny, errNoShareMount
	}
	id, err := s.targetIdentity(t.mount, s.Browser.UserScopedPath(t.mount, t.rel, t.owner), t.write)
	if err != nil {
		return vault.Deny, err
	}
	callerID, _, _ := auth.UserIDFromCtx(c)
	scope, err := s.Store.ScopeOf(ctx, t.mount)
	if err != nil {
		return vault.Deny, err
	}
	recs, err := s.Store.ActiveShares(ctx, scope.ID, int64(callerID))
	if err != nil {
		return vault.Deny, err
	}
	access := make([]vault.Share, 0, len(recs))
	for _, r := range recs {
		access = append(access, r.Access())
	}
	target := vault.Target{OwnerUser: t.owner, ItemID: id.ID, AncestorIDs: id.Ancestors}
	return vault.Decide(m, userFromCtx(c), false, target, access), nil
}

// errNoShareMount: the mount is unknown, plaintext, or has no per-user folders.
var errNoShareMount = errors.New("mount does not support shares")

// targetIdentity resolves the item, falling back to its parent for a write
// whose target does not exist yet.
func (s *Shares) targetIdentity(mount, scoped string, write bool) (lb.ItemIdentity, error) {
	id, err := s.Browser.IdentityFor(mount, scoped)
	if err == nil || !write || !errors.Is(err, fs.ErrNotExist) {
		return id, err
	}
	parent := path.Dir(strings.Trim(scoped, "/"))
	return s.Browser.IdentityFor(mount, parent)
}

// perUserEncryptedMount returns the access-relevant settings of a mount that
// is both encrypted and per-user; shares exist only there.
func (s *Shares) perUserEncryptedMount(name string) (vault.Mount, bool) {
	m, ok := s.Browser.MountConfig(name)
	if !ok || !m.Encrypt || !m.UserSubpath {
		return vault.Mount{}, false
	}
	return vault.Mount{Name: m.Name, AllowedUsers: m.AllowedUsers, UserSubpath: true}, true
}
