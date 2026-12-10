package local

import (
	"context"
	"encoding/base64"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/atrestfs"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/vault"
)

// ShareStore is the slice of vault.Store the share routes need.
type ShareStore interface {
	ScopeOf(ctx context.Context, mountName string) (vault.Scope, error)
	GrantShare(ctx context.Context, in vault.NewShare) (vault.ShareRecord, error)
	RevokeShare(ctx context.Context, id string) (vault.ShareRecord, error)
	Share(ctx context.Context, id string) (vault.ShareRecord, error)
	SharesOnItem(ctx context.Context, scopeID string, item [16]byte) ([]vault.ShareRecord, error)
	SharesForRecipient(ctx context.Context, recipient int64) ([]vault.ShareRecord, error)
	ActiveShares(ctx context.Context, scopeID string, recipient int64) ([]vault.ShareRecord, error)
	Audit(ctx context.Context, ev vault.AuditEvent) error
}

// UserDirectory resolves users for share requests (auth.Store).
type UserDirectory interface {
	GetUserByID(ctx context.Context, id int) (*auth.User, error)
	GetUserByUsername(ctx context.Context, username string) (*auth.User, error)
	ListUsers(ctx context.Context) ([]auth.User, error)
}

// adminAuditWindow bounds admin-access audit rows: one per admin, mount,
// subtree owner and access kind per window, so an admin playing a video does
// not write a row per HLS segment.
const adminAuditWindow = 10 * time.Minute

// Shares serves per-item shares on encrypted per-user mounts and gates
// cross-user access on the local routes. Store nil (no key store on this node)
// leaves shares unavailable: every share route answers as if the mount were
// plaintext and the gate refuses cross-user access.
type Shares struct {
	Browser *lb.Browser
	Store   ShareStore
	Users   UserDirectory

	mu        sync.Mutex
	adminSeen map[string]time.Time
	now       func() time.Time
}

// NewShares wires the share routes.
func NewShares(b *lb.Browser, store ShareStore, users UserDirectory) *Shares {
	return &Shares{Browser: b, Store: store, Users: users, adminSeen: map[string]time.Time{}, now: time.Now}
}

// shareJSON is the API shape of one share.
type shareJSON struct {
	ID                string    `json:"id"`
	Mount             string    `json:"mount"`
	Path              string    `json:"path"`
	ItemKind          string    `json:"itemKind"`
	ItemID            string    `json:"itemId"`
	OwnerUsername     string    `json:"ownerUsername"`
	RecipientUserID   int64     `json:"recipientUserId"`
	RecipientUsername string    `json:"recipientUsername"`
	CanWrite          bool      `json:"canWrite"`
	CreatedAt         time.Time `json:"createdAt"`
	Stale             bool      `json:"stale"`
}

func toShareJSON(r vault.ShareRecord) shareJSON {
	return shareJSON{
		ID: r.ID, Mount: r.MountName, Path: r.MountPath, ItemKind: r.ItemKind,
		ItemID:        base64.StdEncoding.EncodeToString(r.ItemID[:]),
		OwnerUsername: r.OwnerUsername, RecipientUserID: r.RecipientUserID,
		RecipientUsername: r.RecipientUsername, CanWrite: r.CanWrite, CreatedAt: r.CreatedAt,
	}
}

// shareRequest is the POST body.
type shareRequest struct {
	Mount           string `json:"mount" binding:"required"`
	Path            string `json:"path"`
	RecipientUserID int64  `json:"recipientUserId" binding:"required"`
	CanWrite        *bool  `json:"canWrite"`
}

// Create handles POST /api/local/shares (owner, or admin with ?user=).
func (s *Shares) Create() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req shareRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid request")
			return
		}
		owner, ok := s.ownerView(c, req.Mount)
		if !ok {
			return
		}
		item, ok := s.ownedItem(c, req.Mount, owner.Username, req.Path)
		if !ok {
			return
		}
		recipient, ok := s.recipient(c, req.Mount, owner, req.RecipientUserID)
		if !ok {
			return
		}
		rec, err := s.Store.GrantShare(c.Request.Context(), vault.NewShare{
			Scope: item.scope, OwnerUserID: int64(owner.ID), ItemKind: item.kind, ItemID: item.id.ID,
			MountPath: req.Path, RecipientUserID: int64(recipient.ID), CanWrite: req.CanWrite != nil && *req.CanWrite,
		})
		if err != nil {
			respondShareFailure(c, err)
			return
		}
		s.audit(c, vault.AuditShareGrant, rec)
		c.JSON(http.StatusCreated, toShareJSON(rec))
	}
}

// List handles GET /api/local/shares?mount=&path=: the grants on one of the
// caller's items (owner view; an admin may pass ?user=).
func (s *Shares) List() gin.HandlerFunc {
	return func(c *gin.Context) {
		mount := c.Query("mount")
		owner, ok := s.ownerView(c, mount)
		if !ok {
			return
		}
		item, ok := s.ownedItem(c, mount, owner.Username, c.Query("path"))
		if !ok {
			return
		}
		recs, err := s.Store.SharesOnItem(c.Request.Context(), item.scope.ID, item.id.ID)
		if err != nil {
			respondShareFailure(c, err)
			return
		}
		out := make([]shareJSON, 0, len(recs))
		for _, r := range recs {
			if r.OwnerUserID == int64(owner.ID) {
				out = append(out, toShareJSON(r))
			}
		}
		c.JSON(http.StatusOK, out)
	}
}

// SharedWithMe handles GET /api/local/shares/shared-with-me. A share whose
// path no longer resolves to the shared identity is reported stale (the item
// was moved, renamed or deleted); it still authorizes the item wherever it is
// now, but cannot be opened from this list.
func (s *Shares) SharedWithMe() gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, _, ok := auth.UserIDFromCtx(c)
		if !ok || s.Store == nil {
			c.JSON(http.StatusOK, []shareJSON{})
			return
		}
		recs, err := s.Store.SharesForRecipient(c.Request.Context(), int64(userID))
		if err != nil {
			respondShareFailure(c, err)
			return
		}
		username := userFromCtx(c)
		out := make([]shareJSON, 0, len(recs))
		for _, r := range recs {
			if !s.Browser.UserCanAccess(username, r.MountName) {
				continue // removed from the mount: the share no longer applies
			}
			j := toShareJSON(r)
			j.Stale = s.isStale(r)
			out = append(out, j)
		}
		c.JSON(http.StatusOK, out)
	}
}

// isStale reports whether the recorded path no longer holds the shared item.
func (s *Shares) isStale(r vault.ShareRecord) bool {
	id, err := s.Browser.IdentityFor(r.MountName, s.Browser.UserScopedPath(r.MountName, r.MountPath, r.OwnerUsername))
	return err != nil || id.ID != r.ItemID
}

// Delete handles DELETE /api/local/shares/:id (owner or admin).
func (s *Shares) Delete() gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, isAdmin, ok := auth.UserIDFromCtx(c)
		if !ok || s.Store == nil {
			httpshared.RespondErrorMessage(c, http.StatusNotFound, "share not found")
			return
		}
		ctx := c.Request.Context()
		rec, err := s.Store.Share(ctx, c.Param("id"))
		if errors.Is(err, vault.ErrShareNotFound) {
			httpshared.RespondErrorMessage(c, http.StatusNotFound, "share not found")
			return
		}
		if err != nil {
			respondShareFailure(c, err)
			return
		}
		if rec.OwnerUserID != int64(userID) && !isAdmin {
			httpshared.RespondErrorMessage(c, http.StatusForbidden, codeShareOwnerOnly)
			return
		}
		if rec, err = s.Store.RevokeShare(ctx, rec.ID); err != nil {
			respondShareFailure(c, err)
			return
		}
		s.audit(c, vault.AuditShareRevoke, rec)
		c.Status(http.StatusNoContent)
	}
}

// recipientJSON is one candidate recipient.
type recipientJSON struct {
	ID       int    `json:"id"`
	Username string `json:"username"`
}

// Recipients handles GET /api/local/shares/recipients?mount=: the active users
// allowed on the mount, other than the caller.
func (s *Shares) Recipients() gin.HandlerFunc {
	return func(c *gin.Context) {
		mount := c.Query("mount")
		owner, ok := s.ownerView(c, mount)
		if !ok {
			return
		}
		users, err := s.Users.ListUsers(c.Request.Context())
		if err != nil {
			respondShareFailure(c, err)
			return
		}
		out := []recipientJSON{}
		for _, u := range users {
			if u.ID != owner.ID && u.Status == auth.StatusActive && s.Browser.UserCanAccess(u.Username, mount) {
				out = append(out, recipientJSON{ID: u.ID, Username: u.Username})
			}
		}
		c.JSON(http.StatusOK, out)
	}
}

// ownerView checks that the mount supports shares and returns the subtree
// owner the request acts for: the caller, or ?user= for an admin. A recipient
// browsing someone else's share is not the owner and is refused.
func (s *Shares) ownerView(c *gin.Context, mount string) (*auth.User, bool) {
	if _, shared := c.Get(shareOwnerKey); shared {
		httpshared.RespondErrorMessage(c, http.StatusForbidden, codeShareOwnerOnly)
		return nil, false
	}
	if !s.shareableMount(c, mount) || !CheckMountAccess(s.Browser, c, mount) {
		return nil, false
	}
	owner, err := s.Users.GetUserByUsername(c.Request.Context(), scopeUser(c))
	if err != nil || owner == nil {
		httpshared.RespondErrorMessage(c, http.StatusForbidden, codeShareOwnerOnly)
		return nil, false
	}
	return owner, true
}

// shareableMount answers the contract codes for mounts without shares.
func (s *Shares) shareableMount(c *gin.Context, mount string) bool {
	m, ok := s.Browser.MountConfig(mount)
	switch {
	case !ok || !m.Encrypt || s.Store == nil:
		httpshared.RespondErrorMessage(c, http.StatusConflict, codeShareNotEncrypted)
	case !m.UserSubpath:
		httpshared.RespondErrorMessage(c, http.StatusConflict, codeShareNotPerUser)
	default:
		return true
	}
	return false
}

// ownedItemRef is a resolved item in the owner's subtree.
type ownedItemRef struct {
	scope vault.Scope
	kind  string
	id    lb.ItemIdentity
}

// ownedItem resolves path in owner's subtree to its identity and scope.
func (s *Shares) ownedItem(c *gin.Context, mount, owner, rel string) (ownedItemRef, bool) {
	id, err := s.Browser.IdentityFor(mount, s.Browser.UserScopedPath(mount, rel, owner))
	if err == nil {
		var scope vault.Scope
		if scope, err = s.Store.ScopeOf(c.Request.Context(), mount); err == nil {
			kind := vault.ItemFile
			if id.IsDir {
				kind = vault.ItemDir
			}
			return ownedItemRef{scope: scope, kind: kind, id: id}, true
		}
	}
	switch {
	case errors.Is(err, lb.ErrNoIdentity):
		httpshared.RespondErrorMessage(c, http.StatusConflict, codeShareNotEncrypted)
	case errors.Is(err, fs.ErrNotExist) || errors.Is(err, vault.ErrScopeMissing) || isTraversalErr(err):
		httpshared.RespondErrorMessage(c, http.StatusNotFound, codeShareTargetMissing)
	default:
		respondShareFailure(c, err)
	}
	return ownedItemRef{}, false
}

// recipient loads the recipient and checks they may use the mount.
func (s *Shares) recipient(c *gin.Context, mount string, owner *auth.User, id int64) (*auth.User, bool) {
	u, err := s.Users.GetUserByID(c.Request.Context(), int(id))
	if err != nil || u == nil || u.ID == owner.ID || u.Status != auth.StatusActive ||
		!s.Browser.UserCanAccess(u.Username, mount) {
		httpshared.RespondErrorMessage(c, http.StatusForbidden, codeShareRecipientDenied)
		return nil, false
	}
	return u, true
}

// audit records a share event; a failed audit write is logged, not fatal (the
// structured log line is still emitted by vault.Store.Audit).
func (s *Shares) audit(c *gin.Context, action string, r vault.ShareRecord) {
	actor, _, _ := auth.UserIDFromCtx(c)
	if err := s.Store.Audit(c.Request.Context(), vault.AuditEvent{
		Action: action, ActorUserID: int64(actor), MountName: r.MountName,
		SubjectID: r.ID, TargetUserID: r.RecipientUserID,
	}); err != nil {
		log.Printf("[WARN] at-rest audit %s: %v", action, err)
	}
}

// auditAdmin records an admin acting inside another user's subtree on an
// encrypted mount (reads and writes), at most once per adminAuditWindow.
func (s *Shares) auditAdmin(c *gin.Context, claims *auth.Claims, owner string) {
	mount := c.Query("mount")
	if s.Store == nil || mount == "" || !s.Browser.MountEncrypted(mount) {
		return
	}
	action := vault.AuditAdminRead
	if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
		action = vault.AuditAdminWrite
	}
	if !s.firstInWindow(claims.Username + "\x00" + mount + "\x00" + owner + "\x00" + action) {
		return
	}
	var target int64
	if u, err := s.Users.GetUserByUsername(c.Request.Context(), owner); err == nil && u != nil {
		target = int64(u.ID)
	}
	if err := s.Store.Audit(c.Request.Context(), vault.AuditEvent{
		Action: action, ActorUserID: int64(claims.UserID), MountName: mount,
		TargetUserID: target, Detail: c.FullPath(),
	}); err != nil {
		log.Printf("[WARN] at-rest audit %s: %v", action, err)
	}
}

// firstInWindow reports whether key was not seen within adminAuditWindow, and
// records it. Expired keys are pruned on the way.
func (s *Shares) firstInWindow(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for k, at := range s.adminSeen {
		if now.Sub(at) >= adminAuditWindow {
			delete(s.adminSeen, k)
		}
	}
	if _, seen := s.adminSeen[key]; seen {
		return false
	}
	s.adminSeen[key] = now
	return true
}

// respondShareFailure answers a store / key-store failure without echoing it:
// vault errors may carry key-store detail (CLAUDE.md: never echo them on
// encrypted paths). A mount being re-keyed gets its own clear answer.
func respondShareFailure(c *gin.Context, err error) {
	if errors.Is(err, lb.ErrMountRekeying) || errors.Is(err, atrestfs.ErrRetired) {
		httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, msgMountRekeying)
		return
	}
	log.Printf("local shares: %s", httpshared.SanitizeForLog(err.Error()))
	httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "share operation failed")
}
