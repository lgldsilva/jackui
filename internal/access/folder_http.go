package access

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
)

func (s *Service) registerFolders(self, admin *gin.RouterGroup) {
	admin.GET("/admin/permissions/resources", s.resources)
	admin.PUT("/admin/permissions/resources", s.replaceResources)
	self.GET("/shares", s.listShares)
	self.POST("/shares", s.createShare)
	self.DELETE("/shares/:id", s.revokeShare)
	self.GET("/shares/:id/files", s.sharedFiles)
	self.GET("/shares/:id/media", s.sharedMedia)
}

var (
	errForbiddenFolder = errors.New("access denied")
	errBadFolder       = errors.New("invalid folder, account or actions")
	errAbsentShare     = errors.New("share unavailable")
)

func (s *Service) folderReply(c *gin.Context, body any, err error) {
	c.Header("Cache-Control", "private, no-store")
	switch {
	case errors.Is(err, errForbiddenFolder):
		c.JSON(http.StatusForbidden, gin.H{"error": errForbiddenFolder.Error()})
	case errors.Is(err, errBadFolder):
		c.JSON(http.StatusBadRequest, gin.H{"error": errBadFolder.Error()})
	case errors.Is(err, errAbsentShare), errors.Is(err, sql.ErrNoRows):
		c.JSON(http.StatusNotFound, gin.H{"error": errAbsentShare.Error()})
	case err != nil && !errors.Is(err, ErrStale) && !errors.Is(err, ErrNotFound):
		// Do not log filesystem or database details (may contain private paths).
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "access policy unavailable"})
	default:
		s.reply(c, body, err)
	}
}

func folderID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.AbortWithStatus(http.StatusBadRequest)
		return 0, false
	}
	return id, true
}

type folderActor struct {
	id     int
	rights map[string]bool
}

func folderCaller(c *gin.Context, q querier, operation string) (folderActor, error) {
	claims, ok := auth.ClaimsFromCtx(c)
	if !ok || claims.UserID <= 0 || FromContext(c) == nil {
		return folderActor{}, errForbiddenFolder
	}
	ctx := c.Request.Context()
	st, err := readState(ctx, q)
	if err != nil {
		return folderActor{}, err
	}
	e, err := loadSubject(ctx, q, claims.UserID)
	if err != nil {
		return folderActor{}, err
	}
	e.subject.Device = claims.AMR == auth.AMRDevice
	rights := Effective(e.subject, true)
	if !st.Active || (operation == Self && !rights[Play] && !rights[Share]) || (operation != Self && !rights[operation]) {
		return folderActor{}, errForbiddenFolder
	}
	return folderActor{id: claims.UserID, rights: rights}, nil
}

// Mutations re-read the policy and actor after acquiring the same lock as
// account and profile changes. An audit failure rolls back the mutation.
func (s *Service) changeFolder(c *gin.Context, op string, change func(context.Context, *sql.Tx, folderActor) (Audit, error)) error {
	ctx := c.Request.Context()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = lockPolicy(ctx, tx); err != nil {
		return err
	}
	actor, err := folderCaller(c, tx, op)
	if err != nil {
		return err
	}
	a, err := change(ctx, tx, actor)
	if err != nil {
		return err
	}
	a.Actor, a.Result = actor.id, "ok"
	if err = writeAudit(ctx, tx, a); err != nil {
		return err
	}
	if err = bumpPolicy(ctx, tx); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.Invalidate()
	return nil
}
