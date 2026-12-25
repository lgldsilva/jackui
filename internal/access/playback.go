package access

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/local"
)

// A long response must not keep a grant forever. Recheck before the next
// write, never from a goroutine holding a recycled gin.Context.
const playbackInterval = 2 * time.Second

type playbackWriter struct {
	gin.ResponseWriter
	ctx     context.Context // NOSONAR: Write has no context parameter; this is the wrapped request's
	end     context.CancelFunc
	check   func(context.Context) bool
	next    time.Time
	revoked bool
}

// WatchPlayback also ends the request when the grant goes away: a handler that
// only waits (an event stream between two events) would otherwise keep a
// connection that never speaks again, and its client would never reconnect.
func WatchPlayback(c *gin.Context, check func(context.Context) bool) bool {
	ctx, end := context.WithCancel(c.Request.Context())
	w := &playbackWriter{ResponseWriter: c.Writer, ctx: ctx, end: end, check: check}
	if !w.permitted() {
		return false
	}
	c.Request = c.Request.WithContext(ctx)
	c.Writer = w
	return true
}

func (w *playbackWriter) permitted() bool {
	if w.revoked || w.ctx.Err() != nil {
		return false
	}
	if time.Now().Before(w.next) {
		return true
	}
	ctx, cancel := context.WithTimeout(w.ctx, playbackInterval)
	defer cancel()
	w.next = time.Now().Add(playbackInterval)
	if w.revoked = !w.check(ctx); w.revoked {
		w.end()
		return false
	}
	if !w.Written() {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	return true
}

func (w *playbackWriter) Write(p []byte) (int, error) {
	if !w.permitted() {
		return 0, fs.ErrPermission
	}
	if !w.Written() {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	return w.ResponseWriter.Write(p)
}

func (w *playbackWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

// SafeLocalPath rejects aliases even inside a mount, where following a link
// could turn a public sibling into a denied directory. Missing components
// are allowed for create/upload. Browser still resolves the actual open.
func SafeLocalPath(b *local.Browser, username, mount, relativePath string) bool {
	return safeLocalPath(b, username, mount, relativePath) == nil
}

var (
	errUnsafePath = errors.New("path is not safe to serve")
	// errUnreadable: the path could not be inspected, as opposed to inspected
	// and refused. Only a stream already in progress forgives it, and briefly.
	errUnreadable = errors.New("path could not be read")
)

// lstat is replaced in tests to stand in for a mount that stops answering.
var lstat = os.Lstat

func safeLocalPath(b *local.Browser, username, mount, relativePath string) error {
	return safePathOf(b, username, username, mount, relativePath)
}

// safePathOf is safeLocalPath in the folder of another account: viewer has to
// see the mount, folder only names where the path is.
func safePathOf(b *local.Browser, viewer, folder, mount, relativePath string) error {
	if b == nil || !validFolderPath(relativePath) || !b.UserCanAccess(viewer, mount) {
		return errUnsafePath
	}
	if b.IsUserSubpath(mount) && (!validFolderPath(folder) || folder == "" || strings.Contains(folder, "/")) {
		return errUnsafePath
	}
	root, err := b.JoinPathFor(mount, "", "")
	if err != nil {
		return errUnsafePath
	}
	abs, err := b.JoinPathFor(mount, relativePath, folder)
	if err != nil || !filepath.IsLocal(relativeToRoot(root, abs)) {
		return errUnsafePath
	}
	for p := abs; p != root; p = filepath.Dir(p) {
		info, err := lstat(p)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case errors.Is(err, syscall.ENOTDIR):
			return errUnsafePath // an ancestor is a file: nothing transient about it
		case err != nil:
			return errUnreadable
		case info.Mode()&os.ModeSymlink != 0:
			return errUnsafePath
		}
	}
	return nil
}

func relativeToRoot(root, abs string) string { rel, _ := filepath.Rel(root, abs); return rel }

func FromContext(c *gin.Context) *Service {
	v, _ := c.Get("access.service")
	s, _ := v.(*Service)
	return s
}
