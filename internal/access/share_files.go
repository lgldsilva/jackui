package access

import (
	"context"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/local"
	"golang.org/x/sys/unix"
)

func sharePath(p string) bool {
	return validFolderPath(p) && !strings.HasPrefix(p, ".") && !strings.Contains(p, "/.")
}

// Pin every directory before opening the next component. O_NOFOLLOW closes
// the symlink-swap window between Browser validation and the actual open.
// The caller transfers ownership of base, even on error.
func openBelow(base *os.File, relative string, directory bool) (*os.File, error) {
	if relative == "" {
		return base, nil
	}
	parts := strings.Split(relative, "/")
	for i, part := range parts {
		if part == "." || strings.HasPrefix(part, "..") || !filepath.IsLocal(part) {
			_ = base.Close()
			return nil, errAbsentShare
		}
		flags := unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
		if i < len(parts)-1 || directory {
			flags |= unix.O_DIRECTORY
		}
		fd, err := unix.Openat(int(base.Fd()), part, flags, 0)
		_ = base.Close()
		if err != nil {
			return nil, errAbsentShare
		}
		base = os.NewFile(uintptr(fd), part)
	}
	return base, nil
}

func (s *Service) shareRoot(g grant) (*os.File, string, error) {
	if s.Browser == nil || !sharePath(g.Path) {
		return nil, "", errAbsentShare
	}
	// Use one snapshot when an administrator concurrently replaces mounts.
	b := local.NewBrowser(s.Browser.Config())
	if !b.IsUserSubpath(g.Mount) || !b.UserCanAccess(g.Username, g.Mount) || !SafeLocalPath(b, g.owner, g.Mount, g.Path) {
		return nil, "", errAbsentShare
	}
	if _, err := b.ResolvePathFor(g.Mount, g.Path, g.owner); err != nil {
		return nil, "", errAbsentShare
	}
	root, err := b.ResolvePathFor(g.Mount, "", "")
	if err != nil {
		return nil, "", errAbsentShare
	}
	mount, err := os.Open(root)
	if err != nil {
		return nil, "", errAbsentShare
	}
	dir, err := openBelow(mount, b.UserScopedPath(g.Mount, g.Path, g.owner), true)
	if err != nil {
		return nil, "", err
	}
	info, err := dir.Stat()
	if err != nil {
		_ = dir.Close()
		return nil, "", errAbsentShare
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		_ = dir.Close()
		return nil, "", errAbsentShare
	}
	key := resourceHash(fmt.Sprintf("%s\x00%s\x00%d:%d", root, g.owner, st.Dev, st.Ino))
	if g.key != "" && g.key != key {
		_ = dir.Close()
		return nil, "", errAbsentShare
	}
	return dir, key, nil
}

type sharedRequest struct {
	id       int64
	uid      int
	relative string
	media    bool
}

func (s *Service) sharedRequest(c *gin.Context, media bool) (sharedRequest, bool) {
	id, ok := folderID(c)
	if !ok {
		return sharedRequest{}, false
	}
	actor, err := folderCaller(c, s.DB, Play)
	if err != nil {
		s.folderReply(c, nil, err)
		return sharedRequest{}, false
	}
	p := c.Query("path")
	if !sharePath(p) || (media && !local.IsPlayable(p)) {
		s.folderReply(c, nil, errBadFolder)
		return sharedRequest{}, false
	}
	return sharedRequest{id, actor.id, p, media}, true
}

func (s *Service) openShared(ctx context.Context, r sharedRequest) (*os.File, bool, error) {
	g, err := readGrant(s.DB.QueryRowContext(ctx, grantQuery+` WHERE s.id=$1 AND s.user_id=$2 AND EXISTS (SELECT 1 FROM access_policy WHERE id=1 AND active)`, r.id, r.uid))
	if err != nil {
		return nil, false, err
	}
	play := slices.Contains(g.Actions, Play)
	if !slices.Contains(g.Actions, "list") || (r.media && !play) {
		return nil, false, errAbsentShare
	}
	if err = s.allowGrant(ctx, s.DB, g); err != nil {
		return nil, false, err
	}
	dir, _, err := s.shareRoot(g)
	if err != nil {
		return nil, false, err
	}
	file, err := openBelow(dir, r.relative, !r.media)
	return file, play, err
}

type sharedEntry struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	IsDir      bool   `json:"isDir"`
	IsPlayable bool   `json:"isPlayable"`
}

func (s *Service) sharedFiles(c *gin.Context) {
	r, ok := s.sharedRequest(c, false)
	if !ok {
		return
	}
	dir, play, err := s.openShared(c.Request.Context(), r)
	if err != nil {
		s.folderReply(c, nil, err)
		return
	}
	defer func() { _ = dir.Close() }()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		s.folderReply(c, nil, errAbsentShare)
		return
	}
	list := []sharedEntry{}
	for _, e := range entries {
		if !sharePath(e.Name()) || (!e.IsDir() && (!e.Type().IsRegular() || !local.IsPlayable(e.Name()))) {
			continue
		}
		list = append(list, sharedEntry{e.Name(), path.Join(r.relative, e.Name()), e.IsDir(), !e.IsDir() && play})
	}
	slices.SortFunc(list, func(a, b sharedEntry) int { return strings.Compare(a.Name, b.Name) })
	c.Header("Cache-Control", "private, no-store")
	s.folderReply(c, list, nil)
}

func (s *Service) sharedMedia(c *gin.Context) {
	r, ok := s.sharedRequest(c, true)
	if !ok {
		return
	}
	file, _, err := s.openShared(c.Request.Context(), r)
	if err != nil {
		s.folderReply(c, nil, err)
		return
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		s.folderReply(c, nil, errAbsentShare)
		return
	}
	if !WatchPlayback(c, func(ctx context.Context) bool {
		current, _, err := s.openShared(ctx, r)
		if err != nil {
			return false
		}
		defer func() { _ = current.Close() }()
		stat, err := current.Stat()
		return err == nil && os.SameFile(info, stat)
	}) {
		s.folderReply(c, nil, errAbsentShare)
		return
	}
	contentType := mime.TypeByExtension(path.Ext(r.relative))
	if !strings.HasPrefix(contentType, "video/") && !strings.HasPrefix(contentType, "audio/") {
		contentType = "application/octet-stream"
	}
	c.Header("Content-Type", contentType)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "sandbox")
	http.ServeContent(c.Writer, c.Request, path.Base(r.relative), info.ModTime(), file)
}
