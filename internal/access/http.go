package access

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
)

const ctxPermissions = "access.permissions"

// Enforce applies the policy to every /api request once it is active. Before
// activation it only passes through (the legacy middleware still applies), so
// installing it changes nothing until an admin activates the reviewed preview.
// Must run after auth.Required.
func (s *Service) Enforce() gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := auth.ClaimsFromCtx(c)
		if !ok {
			c.Next()
			return
		}
		// Unknown state fails closed: it may well be active.
		pre, err := s.State(c.Request.Context())
		if err != nil {
			unavailable(c, err)
			return
		}
		if !pre.Active {
			c.Next()
			return
		}
		d, err := s.Decide(c.Request.Context(), claims)
		if err != nil {
			unavailable(c, err)
			return
		}
		if !d.State.Active { // deactivated between the two reads
			c.Next()
			return
		}
		key := Classify(c.Request.Method, routeOf(c))
		if !allowed(d, key) && !readdRoute(c.Request.Method, routeOf(c), d) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "permission denied", "permission": key})
			return
		}
		narrowClaims(c, claims, d.Role)
		c.Set(ctxPermissions, d.Permissions)
		c.Set("access.service", s)
		c.Set("access.version", d.State.Version)
		if !s.guardResource(c, claims, d, key) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "permission denied", "permission": key})
			return
		}
		c.Next()
	}
}

// allowed: Self routes need only an account that may do anything at all
// (pending, disabled and deleted accounts get nothing); unknown routes never.
func allowed(d Decision, key string) bool {
	switch key {
	case Self:
		return d.Role != ""
	case Deny:
		return false
	default:
		return d.Permissions[key]
	}
}

// narrowClaims makes every handler that reads the claims (isAdmin scoping,
// owner checks, SSE fan-out) see the profile in force, not the token's.
func narrowClaims(c *gin.Context, claims *auth.Claims, role auth.Role) {
	if claims.Role == role {
		return
	}
	cp := *claims
	cp.Role = role
	auth.SetClaims(c, &cp)
}

func unavailable(c *gin.Context, err error) {
	slog.WarnContext(c.Request.Context(), "access: policy unavailable", "err", err)
	c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "access policy unavailable"})
}

// routeOf prefers gin's route template (stable, parameter-free); catch-all
// relays (edge "/downloads/*path") and unmatched paths fall back to the URL.
func routeOf(c *gin.Context) string {
	if full := c.FullPath(); full != "" && !strings.Contains(full, "*") {
		return full
	}
	return c.Request.URL.Path
}

// Register mounts the permission endpoints. self is the authenticated /api
// group; admin is a group already behind auth.AdminOnly.
func (s *Service) Register(self, admin *gin.RouterGroup) {
	s.registerFolders(self, admin)
	s.registerPolicy(self, admin)
}

func (s *Service) RegisterEdge(self, admin *gin.RouterGroup, relay gin.HandlerFunc) {
	s.registerPolicy(self, admin)
	self.GET("/shares", relay)
	self.POST("/shares", relay)
	self.DELETE("/shares/:id", relay)
	self.GET("/shares/:id/files", relay)
	self.GET("/shares/:id/media", relay)
	admin.GET("/admin/permissions/resources", relay)
	admin.PUT("/admin/permissions/resources", relay)
}

func (s *Service) registerPolicy(self, admin *gin.RouterGroup) {
	self.GET("/auth/me/permissions", s.mine)
	admin.GET("/auth/users/:id/permissions", s.getUser)
	admin.PUT("/auth/users/:id/permissions", s.putUser)
	admin.GET("/admin/permissions/preview", s.preview)
	admin.POST("/admin/permissions/activate", s.activate)
	admin.POST("/admin/permissions/deactivate", s.deactivate)
	admin.GET("/admin/audit", s.audit)
}

func (s *Service) mine(c *gin.Context) {
	claims, ok := auth.ClaimsFromCtx(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthenticated"})
		return
	}
	v, err := s.ViewFor(c.Request.Context(), claims.UserID, claims.AMR == auth.AMRDevice)
	s.reply(c, v, err)
}

func userParam(c *gin.Context) (int, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid user id"})
		return 0, false
	}
	return id, true
}

func (s *Service) getUser(c *gin.Context) {
	id, ok := userParam(c)
	if !ok {
		return
	}
	v, err := s.ViewFor(c.Request.Context(), id, false)
	s.reply(c, v, err)
}

type overridesBody struct {
	Overrides map[string]bool `json:"overrides"`
	Version   *int64          `json:"version"`
}

func (s *Service) putUser(c *gin.Context) {
	id, ok := userParam(c)
	if !ok {
		return
	}
	var body overridesBody
	if err := c.ShouldBindJSON(&body); err != nil || body.Version == nil || body.Overrides == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "overrides and version are required"})
		return
	}
	clean, bad := CleanOverrides(body.Overrides)
	if len(bad) > 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown permission keys", "keys": bad})
		return
	}
	actor, _, _ := auth.UserIDFromCtx(c)
	if _, err := s.SetOverrides(c.Request.Context(), actor, id, clean, *body.Version); err != nil {
		s.reply(c, nil, err)
		return
	}
	v, err := s.ViewFor(c.Request.Context(), id, false)
	s.reply(c, v, err)
}

func (s *Service) preview(c *gin.Context) {
	p, err := s.Preview(c.Request.Context())
	s.reply(c, p, err)
}

func (s *Service) activate(c *gin.Context) {
	var body struct {
		Digest string `json:"digest"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Digest == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "digest is required"})
		return
	}
	actor, _, _ := auth.UserIDFromCtx(c)
	if err := s.Activate(c.Request.Context(), actor, body.Digest); err != nil {
		s.reply(c, nil, err)
		return
	}
	s.preview(c)
}

func (s *Service) deactivate(c *gin.Context) {
	actor, _, _ := auth.UserIDFromCtx(c)
	if err := s.Deactivate(c.Request.Context(), actor); err != nil {
		s.reply(c, nil, err)
		return
	}
	s.preview(c)
}

func (s *Service) audit(c *gin.Context) {
	before, _ := strconv.ParseInt(c.Query("before"), 10, 64)
	limit, _ := strconv.Atoi(c.Query("limit"))
	list, err := s.AuditList(c.Request.Context(), before, limit)
	s.reply(c, list, err)
}

// reply maps service errors to fixed messages; internal errors are logged, not echoed.
func (s *Service) reply(c *gin.Context, body any, err error) {
	switch {
	case err == nil:
		c.JSON(http.StatusOK, body)
	case errors.Is(err, ErrStale):
		c.JSON(http.StatusConflict, gin.H{"error": "changed since it was reviewed: reload and try again"})
	case errors.Is(err, ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "account not found"})
	case errors.Is(err, ErrLastAdmin):
		c.JSON(http.StatusConflict, gin.H{"error": "at least one active administrator must remain"})
	default:
		slog.ErrorContext(c.Request.Context(), "access: request failed", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "access policy unavailable"})
	}
}
