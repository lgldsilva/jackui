package local

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// Why a file was not deleted. The page translates these codes.
const (
	refusedDenied     = "denied"      // outside what the caller may delete
	refusedNotFile    = "not_file"    // gone, a folder or a symlink
	refusedNoCopy     = "no_copy"     // no other copy stays behind
	refusedDifferent  = "different"   // the contents are not the same
	refusedSameFile   = "same_file"   // one file on disk under two names
	refusedRemote     = "remote"      // cannot be compared safely, see below
	refusedDownload   = "downloading" // a download still writes to it, or to the copy
	refusedChanged    = "changed"     // one of the two changed meanwhile
	refusedUnreadable = "unreadable"  // a read failed
	refusedCancelled  = "cancelled"   // the request ended first
	refusedFailed     = "failed"      // the lookup or the removal itself failed
)

// Nothing is deleted on a remote mount (rclone, NFS, SMB). Proving two files
// equal there means downloading both whole, and even then the kernel does not
// tell a copy from a shortcut to the same Drive object: deleting "the other
// copy" could delete the only one.

type dedupDeleteReq struct {
	Mount string   `json:"mount"`
	Paths []string `json:"paths"` // mount-root-relative paths, as returned by LocalDuplicates
	// Keep names the copies the caller leaves in place. They are only a hint of
	// where to look: a file goes when it equals one of these byte by byte.
	Keep []string `json:"keep"`
}

type dedupRefusal struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type dedupResult struct {
	Deleted      int            `json:"deleted"`
	DeletedPaths []string       `json:"deletedPaths"`
	Refused      []dedupRefusal `json:"refused"`
}

// LocalDuplicatesDelete handles POST /api/local/duplicates/delete — removes the
// selected files that are proven copies of one that stays. Same write gate as
// delete (writable mount or admin) and every path is re-checked to live inside
// the caller's scoped root, so a non-admin can't delete another user's file by
// passing a crafted path.
func LocalDuplicatesDelete(b *lb.Browser, dls *downloads.Store, s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		req, ok := bindDedupDeleteReq(c)
		if !ok {
			return
		}
		if !CheckMountAccess(b, c, req.Mount) || !canModifyMount(c, req.Mount) {
			return
		}
		for _, p := range req.Paths {
			if !dedupAllowed(c, req.Mount, p, "delete") {
				refuseResource(c)
				return
			}
		}
		visible := filterVisibleDedupPaths(c, s, req.Mount, req.Paths)
		if len(visible) == 0 {
			c.Abort()
			httpshared.RespondErrorMessage(c, http.StatusNotFound, httpshared.ErrFileNotFound)
			return
		}
		baseAbs, err := b.ResolvePath(req.Mount, ScopePath(b, c, req.Mount, ""))
		if err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		d := dedupDeleter{b: b, purge: newLinkedPurge(c, dls, s), mount: req.Mount, baseAbs: baseAbs}
		keep := readableCopies(c, s, req.Mount, req.Keep)
		stop := keepResponseAlive(c)
		res := d.run(c.Request.Context(), visible, keep)
		stop()
		for _, p := range req.Paths {
			if !slices.Contains(visible, p) { // reads as a file that is not there
				res.Refused = append(res.Refused, dedupRefusal{Path: p, Reason: refusedNotFile})
			}
		}
		c.JSON(http.StatusOK, res)
	}
}

func bindDedupDeleteReq(c *gin.Context) (dedupDeleteReq, bool) {
	var req dedupDeleteReq
	if err := c.ShouldBindJSON(&req); err != nil {
		httpshared.RespondError(c, http.StatusBadRequest, err)
		return req, false
	}
	if req.Mount == "" || len(req.Paths) == 0 {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "mount and paths are required")
		return req, false
	}
	return req, true
}

func dedupAllowed(c *gin.Context, mount, path, action string) bool {
	a := callerAccess(c)
	rel, valid := a.unscoped(mount, path)
	return valid && a.allowed(c.Request.Context(), resource{mount, rel, action, false})
}

// readableCopies drops the copies the caller may not read or see: comparing with
// them would tell their contents.
func readableCopies(c *gin.Context, s *streamer.Streamer, mount string, keep []string) []string {
	out := make([]string, 0, len(keep))
	for _, p := range keep {
		if dedupAllowed(c, mount, p, access.Play) {
			out = append(out, p)
		}
	}
	return filterVisibleDedupPaths(c, s, mount, out)
}

// filterVisibleDedupPaths drops paths behind the closed curtain so bulk-delete
// cannot reach hidden folders via a crafted path list.
func filterVisibleDedupPaths(c *gin.Context, s *streamer.Streamer, mount string, paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if IsLocalPathHidden(c, s, mount, p) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// dedupKeepAlive is well under the usual 60 s of a reverse proxy.
var dedupKeepAlive = 15 * time.Second

// keepResponseAlive sends a space now and then until the returned stop: reading
// two large files takes minutes, a reverse proxy gives up on a silent answer, and
// that would cancel the work. JSON allows the leading spaces.
func keepResponseAlive(c *gin.Context) (stop func()) {
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		tick := time.NewTicker(dedupKeepAlive)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				c.Header("Content-Type", "application/json; charset=utf-8")
				_, _ = c.Writer.WriteString(" ")
				c.Writer.Flush()
			}
		}
	})
	return func() { close(done); wg.Wait() }
}

type dedupDeleter struct {
	b              *lb.Browser
	purge          linkedPurge
	mount, baseAbs string
}

// dedupCommit makes the last check and the removal one step: two requests, each
// keeping the file the other deletes, would otherwise lose both.
var dedupCommit sync.Mutex

func (d dedupDeleter) run(ctx context.Context, paths, keep []string) dedupResult {
	res := dedupResult{DeletedPaths: []string{}, Refused: []dedupRefusal{}}
	going := make(map[string]bool, len(paths))
	for _, p := range paths {
		going[filepath.Clean(p)] = true
	}
	copies := make([]string, 0, len(keep))
	for _, p := range keep {
		if abs, ok := d.resolve(p); ok && !going[filepath.Clean(p)] {
			copies = append(copies, abs)
		}
	}
	for _, p := range paths {
		if reason := d.remove(ctx, p, copies); reason != "" {
			res.Refused = append(res.Refused, dedupRefusal{Path: p, Reason: reason})
			continue
		}
		res.DeletedPaths = append(res.DeletedPaths, p)
	}
	res.Deleted = len(res.DeletedPaths)
	return res
}

func (d dedupDeleter) resolve(p string) (string, bool) {
	abs, err := d.b.ResolvePath(d.mount, p)
	return abs, err == nil && withinBase(d.baseAbs, abs) && !isMountRoot(d.b, abs)
}

// remove deletes p when one of the copies equals it, and says why it did not.
func (d dedupDeleter) remove(ctx context.Context, p string, copies []string) string {
	abs, ok := d.resolve(p)
	if !ok {
		return refusedDenied
	}
	target, reason := openCompared(abs)
	if reason != "" {
		return reason
	}
	defer target.Close()
	if reason := d.busy(ctx, abs); reason != "" {
		return reason
	}
	refused := refusedNoCopy
	for _, other := range copies {
		reason := d.removeCopyOf(ctx, target, other)
		if reason == "" || reason == refusedCancelled {
			return reason
		}
		if reason != refusedNotFile { // the copy is gone: as if not named
			refused = reason
		}
	}
	return refused
}

func (d dedupDeleter) removeCopyOf(ctx context.Context, target *comparedFile, other string) string {
	kept, reason := openCompared(other)
	if reason != "" {
		return reason
	}
	defer kept.Close()
	if os.SameFile(target.info, kept.info) {
		return refusedSameFile
	}
	if reason := d.busy(ctx, other); reason != "" {
		return reason
	}
	if reason := sameContent(ctx, target, kept); reason != "" {
		return reason
	}
	return d.commit(ctx, target, kept)
}

// commit removes target if nothing changed since the comparison, which may have
// taken minutes: the same two files are still at their paths, untouched, and no
// download took one of them over.
func (d dedupDeleter) commit(ctx context.Context, target, kept *comparedFile) string {
	dedupCommit.Lock()
	defer dedupCommit.Unlock()
	for _, f := range []*comparedFile{target, kept} {
		if reason := d.busy(ctx, f.abs); reason != "" {
			return reason
		}
	}
	var linked []downloads.Download
	if d.purge.dls != nil {
		var err error
		if linked, err = d.purge.dls.FindByPathPrefix(ctx, target.abs); err != nil {
			// Never delete on a failed lookup (it would orphan the rows).
			return refusedFailed
		}
	}
	if ctx.Err() != nil {
		return refusedCancelled
	}
	if !target.untouched() || !kept.untouched() {
		return refusedChanged
	}
	if err := os.Remove(target.abs); err != nil {
		return refusedFailed
	}
	d.b.InvalidatePath(target.abs)
	d.purge.run(linked)
	return ""
}

// busy refuses a file that an unfinished download owns. Two of them can be equal
// just because both are still empty, and the bytes of either may yet change.
func (d dedupDeleter) busy(ctx context.Context, abs string) string {
	if d.purge.dls == nil {
		return ""
	}
	writing, err := d.purge.dls.UnfinishedPaths(ctx)
	if err != nil {
		return refusedFailed
	}
	for _, p := range writing {
		if holdsPath(p, abs) {
			return refusedDownload
		}
	}
	return ""
}

func holdsPath(owner, abs string) bool {
	if owner == abs || withinBase(owner, abs) {
		return true
	}
	// The same place reached through a symlinked folder.
	owner, abs = realPath(owner), realPath(abs)
	return owner == abs || withinBase(owner, abs)
}

func realPath(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}

// withinBase reports whether abs sits strictly inside baseAbs (not the base
// itself, not an escape via ..). For non-UserSubpath mounts baseAbs is the
// mount root, so anything under the mount passes; for UserSubpath it's the
// caller's personal subdir, enforcing the per-user boundary.
func withinBase(baseAbs, abs string) bool {
	rel, err := filepath.Rel(baseAbs, abs)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
