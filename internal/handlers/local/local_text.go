package local

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// 1.5 MiB leaves headroom for JSON escaping under middleware.DefaultJSONBodyCap (2 MiB).
const maxEditableTextBytes = 1536 << 10

type mkdirReq struct {
	Mount      string `json:"mount"`
	ParentPath string `json:"parentPath"`
	Name       string `json:"name"`
}

// LocalMkdir handles POST /api/local/mkdir — creates a new subdirectory inside
// a writable mount. Gated by CheckMountAccess, canModifyMount, hidden-curtain,
// Browser.ResolvePath and sanitizeRenameName (CodeQL path-injection barriers).
func LocalMkdir(b *lb.Browser, s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		req, cleanName, ok := bindMkdirReq(c)
		if !ok {
			return
		}
		relPath := joinRelPath(req.ParentPath, cleanName)
		if !mkdirAllowed(b, s, c, req, relPath) {
			return
		}
		createSubdir(b, c, req, cleanName, relPath)
	}
}

func joinRelPath(parent, name string) string {
	if parent == "" {
		return name
	}
	return filepath.ToSlash(filepath.Join(parent, name))
}

func mkdirAllowed(b *lb.Browser, s *streamer.Streamer, c *gin.Context, req mkdirReq, relPath string) bool {
	if req.ParentPath != "" && AbortIfLocalPathHidden(c, s, req.Mount, req.ParentPath) {
		return false
	}
	if AbortIfLocalPathHidden(c, s, req.Mount, relPath) {
		return false
	}
	return CheckMountAccess(b, c, req.Mount) && canModifyMount(c, req.Mount)
}

func createSubdir(b *lb.Browser, c *gin.Context, req mkdirReq, cleanName, relPath string) {
	if b.MountEncrypted(req.Mount) {
		if _, err := b.DiskPathForWrite(req.Mount, relPath, scopeUser(c), true); err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusCreated, gin.H{"created": cleanName, "path": relPath})
		return
	}
	targetAbs, err := b.ResolvePath(req.Mount, ScopePath(b, c, req.Mount, relPath))
	if err != nil {
		httpshared.RespondError(c, http.StatusBadRequest, err)
		return
	}
	parentAbs := filepath.Dir(targetAbs)
	if !ensureParentDir(c, parentAbs) {
		return
	}
	if err := os.Mkdir(targetAbs, 0o755); err != nil {
		if os.IsExist(err) {
			httpshared.RespondErrorMessage(c, http.StatusConflict, "an item with this name already exists")
			return
		}
		httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "failed to create folder")
		return
	}
	b.InvalidatePath(parentAbs)
	c.JSON(http.StatusCreated, gin.H{"created": cleanName, "path": relPath})
}

func bindMkdirReq(c *gin.Context) (mkdirReq, string, bool) {
	var req mkdirReq
	if err := c.ShouldBindJSON(&req); err != nil {
		httpshared.RespondError(c, http.StatusBadRequest, err)
		return req, "", false
	}
	if req.Mount == "" || req.Name == "" {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "mount and name are required")
		return req, "", false
	}
	clean, ok := sanitizeRenameName(req.Name)
	if !ok {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid name: must not contain slashes or '..'")
		return req, "", false
	}
	return req, clean, true
}

func ensureParentDir(c *gin.Context, parentAbs string) bool {
	st, err := os.Stat(parentAbs)
	if err != nil {
		if os.IsNotExist(err) {
			httpshared.RespondErrorMessage(c, http.StatusNotFound, "parent directory not found")
			return false
		}
		httpshared.RespondError(c, http.StatusInternalServerError, err)
		return false
	}
	if !st.IsDir() {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "parent path is not a directory")
		return false
	}
	return true
}

type writeTextReq struct {
	Mount           string `json:"mount"`
	Path            string `json:"path"`
	Content         string `json:"content"`
	CreateOnly      bool   `json:"createOnly"`
	ExpectedModTime string `json:"expectedModTime"`
}

// LocalWriteText handles PUT /api/local/text — creates or atomically saves a
// UTF-8 text/markdown/code file inside a writable mount. Supports createOnly
// (409 if exists) and expectedModTime optimistic concurrency checks.
func LocalWriteText(b *lb.Browser, s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		req, ok := bindWriteTextReq(c)
		if !ok {
			return
		}
		if AbortIfLocalPathHidden(c, s, req.Mount, req.Path) {
			return
		}
		if !CheckMountAccess(b, c, req.Mount) || !canModifyMount(c, req.Mount) {
			return
		}
		if b.MountEncrypted(req.Mount) {
			if !b.CanWriteEncrypted() {
				httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, "encrypted editing is not available on this node")
				return
			}
			if len(req.Content) > maxEditableTextBytes {
				httpshared.RespondErrorMessage(c, http.StatusRequestEntityTooLarge, "file exceeds the editable text limit")
				return
			}
			if req.ExpectedModTime != "" {
				httpshared.RespondErrorMessage(c, http.StatusConflict, "expectedModTime is not supported on encrypted mounts yet")
				return
			}
			existing, _, oerr := func() (interface{ Close() error }, int64, error) {
				rc, _, err := b.OpenFileFor(req.Mount, req.Path, scopeUser(c))
				return rc, 0, err
			}()
			exists := oerr == nil
			if existing != nil {
				_ = existing.Close()
			}
			if req.CreateOnly && exists {
				httpshared.RespondErrorMessage(c, http.StatusConflict, "an item with this name already exists")
				return
			}
			if err := b.WriteFileFor(req.Mount, req.Path, scopeUser(c), []byte(req.Content)); err != nil {
				httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "failed to save file")
				return
			}
			c.JSON(http.StatusOK, gin.H{"path": req.Path, "size": len(req.Content)})
			return
		}
		targetAbs, err := b.ResolvePath(req.Mount, ScopePath(b, c, req.Mount, req.Path))
		if err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		if !checkWritePreconditions(c, targetAbs, req) {
			return
		}
		st, err := writeTextAtomic(targetAbs, []byte(req.Content))
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "failed to save file")
			return
		}
		b.InvalidatePath(filepath.Dir(targetAbs))
		c.JSON(http.StatusOK, gin.H{
			"path":    req.Path,
			"size":    st.Size(),
			"modTime": st.ModTime().UTC().Format(time.RFC3339Nano),
		})
	}
}

func bindWriteTextReq(c *gin.Context) (writeTextReq, bool) {
	var req writeTextReq
	if err := c.ShouldBindJSON(&req); err != nil {
		httpshared.RespondError(c, http.StatusBadRequest, err)
		return req, false
	}
	if req.Mount == "" || req.Path == "" {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrMissingMountOrPathParam)
		return req, false
	}
	if len(req.Content) > maxEditableTextBytes {
		httpshared.RespondErrorMessage(c, http.StatusRequestEntityTooLarge, fmt.Sprintf("content exceeds %d MiB limit", maxEditableTextBytes>>20))
		return req, false
	}
	if !utf8.ValidString(req.Content) {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "content must be valid UTF-8")
		return req, false
	}
	return req, true
}

func checkWritePreconditions(c *gin.Context, targetAbs string, req writeTextReq) bool {
	if !ensureParentDir(c, filepath.Dir(targetAbs)) {
		return false
	}
	st, err := os.Stat(targetAbs)
	if err != nil {
		if os.IsNotExist(err) {
			return true
		}
		httpshared.RespondError(c, http.StatusInternalServerError, err)
		return false
	}
	if st.IsDir() {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, httpshared.ErrPathIsDir)
		return false
	}
	if req.CreateOnly {
		httpshared.RespondErrorMessage(c, http.StatusConflict, "an item with this name already exists")
		return false
	}
	if req.ExpectedModTime != "" {
		exp, perr := time.Parse(time.RFC3339Nano, req.ExpectedModTime)
		if perr != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid expectedModTime")
			return false
		}
		if !st.ModTime().UTC().Truncate(time.Millisecond).Equal(exp.UTC().Truncate(time.Millisecond)) {
			httpshared.RespondErrorMessage(c, http.StatusConflict, "file was modified externally")
			return false
		}
	}
	return true
}

func writeTextAtomic(targetAbs string, data []byte) (os.FileInfo, error) {
	dir := filepath.Dir(targetAbs)
	tmp, err := os.CreateTemp(dir, ".jackui-edit-*")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return nil, err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(tmpPath, targetAbs); err != nil {
		return nil, err
	}
	cleanup = false
	return os.Stat(targetAbs)
}
