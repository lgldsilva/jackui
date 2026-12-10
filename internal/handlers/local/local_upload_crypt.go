package local

import (
	"errors"
	"fmt"
	"io/fs"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lb "github.com/lgldsilva/jackui/internal/local"
)

// sealUpload stores an upload in an encrypted mount: the bytes stream straight
// into a staged container (never a plaintext scratch file on the mount), under
// a protected name, and are verified before the name is published. Collisions
// get the same "name (N).ext" auto-rename as the plaintext path. On failure it
// answers the request and returns ok=false; error bodies never carry key-store
// detail.
func sealUpload(c *gin.Context, b *lb.Browser, fh *multipart.FileHeader, absPath string) (string, bool) {
	src, err := fh.Open()
	if err != nil {
		httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "failed to open uploaded file")
		return "", false
	}
	defer func() { _ = src.Close() }()
	if err := b.MkdirPath(filepath.Dir(absPath)); err != nil {
		httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "failed to create directory")
		return "", false
	}
	target, ok := freeUploadName(b, absPath)
	if !ok {
		httpshared.RespondErrorMessage(c, http.StatusConflict, "too many files with the same name in this directory")
		return "", false
	}
	err = b.CreateFromReader(c.Request.Context(), target, lb.SealSource{R: src, Size: fh.Size})
	if errors.Is(err, fs.ErrExist) {
		httpshared.RespondErrorMessage(c, http.StatusConflict, errNameExists)
		return "", false
	}
	if err != nil {
		httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "failed to write file")
		return "", false
	}
	return filepath.Base(target), true
}

// freeUploadName returns absPath, or the first "stem (N).ext" sibling that does
// not exist yet (looked up through the name layer).
func freeUploadName(b *lb.Browser, absPath string) (string, bool) {
	dir, name := filepath.Dir(absPath), filepath.Base(absPath)
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	candidate := absPath
	for i := 1; i <= 9999; i++ {
		if _, err := b.StatPath(candidate); err != nil {
			return candidate, true
		}
		candidate = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
	}
	return "", false
}
