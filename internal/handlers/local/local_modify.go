package local

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/privateroots"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// linkedBeforeDelete looks up the torrents linked to abs. A failed lookup must
// abort BEFORE the irreversible delete: reading it as "nothing linked" would
// remove the file and leave its rows dangling. It answers the error itself.
func linkedBeforeDelete(c *gin.Context, dls *downloads.Store, abs string) ([]downloads.Download, bool) {
	linked, err := dls.FindByPathPrefix(c.Request.Context(), abs)
	if err != nil {
		if httpshared.AbortIfClientGone(c, err) {
			return nil, false
		}
		httpshared.RespondError(c, http.StatusInternalServerError, err)
		return nil, false
	}
	return linked, true
}

func LocalDelete(b *lb.Browser, dls *downloads.Store, s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		mount := c.Query("mount")
		path := c.Query("path")
		if mount == "" || path == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrMissingMountOrPathParam)
			return
		}
		abs, err := deletablePath(b, deleter{userFromCtx(c), scopeUser(c), isAdminCtx(c)}, mount, path)
		if err != nil {
			respondUndeletable(c, err)
			return
		}
		// Find the torrent(s) linked to this path BEFORE deleting it (the lookup
		// matches on the on-disk file_path). Deleting a local file/folder must
		// also tear down its torrent so it doesn't linger in Downloads, in the
		// piece cache or among the caller's favorites.
		linked, ok := linkedBeforeDelete(c, dls, abs)
		if !ok {
			return
		}
		if err := os.RemoveAll(abs); err != nil {
			httpshared.RespondErrorMessage(c, http.StatusInternalServerError, fmt.Sprintf("failed to delete: %s", err.Error()))
			return
		}
		b.InvalidatePath(abs)
		removed := newLinkedPurge(c, dls, s).run(linked)
		c.JSON(http.StatusOK, gin.H{"message": "deleted successfully", "torrentsRemoved": removed})
	}
}

func respondUndeletable(c *gin.Context, err error) {
	switch {
	case errors.Is(err, errMountDenied):
		httpshared.RespondError(c, http.StatusForbidden, err)
	case errors.Is(err, errMountNotOurs):
		httpshared.RespondErrorMessage(c, http.StatusForbidden, errOnlyMeusDownloads)
	case os.IsNotExist(err):
		httpshared.RespondErrorMessage(c, http.StatusNotFound, errFileOrDirNotFound)
	default:
		httpshared.RespondError(c, http.StatusBadRequest, err)
	}
}

// LocalCleanEmptyDirs handles POST /api/local/clean-empty — removes empty
// subdirectories under the given path (or the mount root when path is empty).
// Same access model as delete: writable mount ("meus downloads") or admin only.
// Only removes truly-empty dirs, never the starting dir or the mount root.
func LocalCleanEmptyDirs(b *lb.Browser) gin.HandlerFunc {
	return func(c *gin.Context) {
		mount := c.Query("mount")
		if mount == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrMissingMountOrPathParam)
			return
		}
		if !CheckMountAccess(b, c, mount) {
			return
		}
		if !canModifyMount(c, mount) {
			return
		}
		cleaned, err := b.RemoveEmptyDirs(mount, ScopePath(b, c, mount, c.Query("path")))
		if err != nil {
			if os.IsNotExist(err) {
				httpshared.RespondErrorMessage(c, http.StatusNotFound, "directory not found")
				return
			}
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"cleaned": cleaned})
	}
}

type folderLockReq struct {
	Mount  string `json:"mount"`
	Path   string `json:"path"`
	Locked bool   `json:"locked"`
}

// LocalSetFolderLock handles POST /api/local/lock — pins/unpins a folder so the
// "clean empty folders" sweep keeps it even with no files inside (a ".keep"
// marker). Same access model as delete/clean: a writable mount ("meus
// downloads") or admin. The mount root can't be pinned.
func LocalSetFolderLock(b *lb.Browser, s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		req, ok := bindFolderLockReq(c)
		if !ok {
			return
		}
		if AbortIfLocalPathHidden(c, s, req.Mount, req.Path) {
			return
		}
		if !CheckMountAccess(b, c, req.Mount) || !canModifyMount(c, req.Mount) {
			return
		}
		if !requireResources(c, resource{req.Mount, req.Path, "edit", false},
			resource{req.Mount, joinRelPath(req.Path, ".keep"), "edit", false}) {
			return
		}
		if err := b.SetFolderLock(req.Mount, ScopePath(b, c, req.Mount, req.Path), req.Locked); err != nil {
			respondFolderLockErr(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"locked": req.Locked})
	}
}

func bindFolderLockReq(c *gin.Context) (folderLockReq, bool) {
	var req folderLockReq
	if err := c.ShouldBindJSON(&req); err != nil {
		httpshared.RespondError(c, http.StatusBadRequest, err)
		return req, false
	}
	if req.Mount == "" || req.Path == "" {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrMissingMountOrPathParam)
		return req, false
	}
	return req, true
}

func respondFolderLockErr(c *gin.Context, err error) {
	if os.IsNotExist(err) {
		httpshared.RespondErrorMessage(c, http.StatusNotFound, "directory not found")
		return
	}
	httpshared.RespondError(c, http.StatusBadRequest, err)
}

func canModifyMount(c *gin.Context, mount string) bool {
	claims, _ := auth.ClaimsFromCtx(c)
	if mayModifyMount(claims != nil && claims.Role == auth.RoleAdmin, mount) {
		return true
	}
	httpshared.RespondErrorMessage(c, http.StatusForbidden, errOnlyMeusDownloads)
	return false
}

func resolveDeletablePath(b *lb.Browser, mount, path string) (string, error) {
	cleanPath := filepath.Clean(path)
	if cleanPath == "" || cleanPath == "." || cleanPath == "/" {
		return "", fmt.Errorf("cannot delete mount root")
	}
	abs, err := b.ResolvePath(mount, path)
	if err != nil {
		return "", err
	}
	if isMountRoot(b, abs) {
		return "", fmt.Errorf("cannot delete mount root")
	}
	if privateroots.Default.Above(abs) {
		return "", errHoldsPrivate
	}
	if _, err := os.Stat(abs); err != nil {
		return "", err
	}
	return abs, nil
}

// errHoldsPrivate: deleting, moving or renaming the folder would take the
// private Drive files of every user with it.
var errHoldsPrivate = errors.New("this folder holds private Drive files")

func isMountRoot(b *lb.Browser, abs string) bool {
	for _, m := range b.Mounts() {
		mountAbs, err := filepath.Abs(m.Path)
		if err == nil && abs == mountAbs {
			return true
		}
	}
	return false
}
