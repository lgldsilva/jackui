package local

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/downloadpurge"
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
	refusedDownload   = "downloading" // a download, seed, move or publication uses it, or the copy
	refusedCache      = "cache"       // the copy that stays is only in the temporary cache
	refusedChanged    = "changed"     // one of the two changed meanwhile
	refusedUnreadable = "unreadable"  // a read failed
	refusedHardLink   = "hard_link"   // one of the two has another name on the disk
	refusedRemoving   = "removing"    // downloads are being removed right now
	refusedUnknown    = "unknown_use" // whether a download needs one of them is not known
	refusedCancelled  = "cancelled"   // the request ended first
	refusedUnsettled  = "unsettled"   // the disk stopped answering halfway: it may be gone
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
	// Unlisted are the deleted files whose download could not be taken off the lists,
	// or whose torrent may still run.
	Unlisted []string `json:"unlisted"`
}

// copyRemover deletes a file proven to be a copy (downloadpurge.Purger).
type copyRemover interface {
	CheckCopy(target, kept downloadpurge.Copy) error
	RemoveCopy(ctx context.Context, target, kept downloadpurge.Copy) (downloadpurge.CopyRemoval, error)
}

// LocalDuplicatesDelete handles POST /api/local/duplicates/delete — removes the
// selected files that are proven copies of one that stays. Same write gate as
// delete (writable mount or admin) and every path is re-checked to live inside
// the caller's scoped root, so a non-admin can't delete another user's file by
// passing a crafted path.
func LocalDuplicatesDelete(b *lb.Browser, p *downloadpurge.Purger, s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		req, ok := bindDedupDeleteReq(c)
		if !ok {
			return
		}
		if !mayDeleteDups(b, c, req) {
			return
		}
		visible := filterVisibleDedupPaths(c, s, b, req.Mount, req.Paths)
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
		if p == nil { // no store tells which downloads use the files
			httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, "duplicates cannot be deleted on this node")
			return
		}
		d := dedupDeleter{b: b, copies: p, purge: newLinkedPurge(c, nil, s), mount: req.Mount, baseAbs: baseAbs}
		keep := readableCopies(c, s, b, req)
		stop := keepResponseAlive(c)
		res := d.run(c.Request.Context(), visible, keep)
		stop()
		res.refuseHidden(req.Paths, visible)
		c.JSON(http.StatusOK, res)
	}
}

// refuseHidden reports the paths behind the curtain as files that are not there.
func (r *dedupResult) refuseHidden(paths, visible []string) {
	for _, p := range paths {
		if !slices.Contains(visible, p) {
			r.Refused = append(r.Refused, dedupRefusal{Path: p, Reason: refusedNotFile})
		}
	}
}

// mayDeleteDups answers the request itself when the caller may not.
func mayDeleteDups(b *lb.Browser, c *gin.Context, req dedupDeleteReq) bool {
	if !CheckMountAccess(b, c, req.Mount) || !canModifyMount(c, req.Mount) {
		return false
	}
	for _, p := range req.Paths {
		if !dedupAllowed(c, req.Mount, p, "delete") {
			refuseResource(c)
			return false
		}
	}
	return true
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
func readableCopies(c *gin.Context, s *streamer.Streamer, b *lb.Browser, req dedupDeleteReq) []string {
	out := make([]string, 0, len(req.Keep))
	for _, p := range req.Keep {
		if dedupAllowed(c, req.Mount, p, access.Play) {
			out = append(out, p)
		}
	}
	return filterVisibleDedupPaths(c, s, b, req.Mount, out)
}

// filterVisibleDedupPaths drops paths behind the closed curtain so bulk-delete
// cannot reach hidden folders via a crafted path list. Hidden folders are stored
// without the user's own folder, which the scan leaves in the paths it returns.
func filterVisibleDedupPaths(c *gin.Context, s *streamer.Streamer, b *lb.Browser, mount string, paths []string) []string {
	out, own := make([]string, 0, len(paths)), userFolder(b, mount, scopeUser(c))
	for _, p := range paths {
		if IsLocalPathHidden(c, s, mount, strings.TrimPrefix(normLocalRel(p), own)) {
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
	copies         copyRemover
	purge          linkedPurge
	mount, baseAbs string
}

func (d dedupDeleter) run(ctx context.Context, paths, keep []string) dedupResult {
	res := dedupResult{DeletedPaths: []string{}, Refused: []dedupRefusal{}, Unlisted: []string{}}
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
		unlisted, reason := d.remove(ctx, p, copies)
		if reason != "" {
			res.Refused = append(res.Refused, dedupRefusal{Path: p, Reason: reason})
			continue
		}
		res.DeletedPaths = append(res.DeletedPaths, p)
		if unlisted {
			res.Unlisted = append(res.Unlisted, p)
		}
	}
	res.Deleted = len(res.DeletedPaths)
	return res
}

func (d dedupDeleter) resolve(p string) (string, bool) {
	abs, err := d.b.ResolvePath(d.mount, p)
	return abs, err == nil && withinBase(d.baseAbs, abs) && !isMountRoot(d.b, abs)
}

// remove deletes p when one of the copies equals it, and says why it did not.
// unlisted: it did, but its download is still in the lists.
func (d dedupDeleter) remove(ctx context.Context, p string, copies []string) (unlisted bool, reason string) {
	abs, ok := d.resolve(p)
	if !ok {
		return false, refusedDenied
	}
	target, reason := openCompared(abs)
	if reason != "" {
		return false, reason
	}
	defer target.Close()
	refused := refusedNoCopy
	for _, other := range copies {
		unlisted, reason := d.removeCopyOf(ctx, target, other)
		if reason == "" || reason == refusedCancelled || reason == refusedUnsettled {
			return unlisted, reason
		}
		if reason != refusedNotFile { // the copy is gone: as if not named
			refused = reason
		}
	}
	return false, refused
}

func (d dedupDeleter) removeCopyOf(ctx context.Context, target *comparedFile, other string) (unlisted bool, reason string) {
	kept, reason := openCompared(other)
	if reason != "" {
		return false, reason
	}
	defer kept.Close()
	if os.SameFile(target.info, kept.info) {
		return false, refusedSameFile
	}
	// Asked again by RemoveCopy; here it saves reading two large files for nothing.
	if err := d.copies.CheckCopy(target.copy(), kept.copy()); err != nil {
		return false, refusalOf(ctx, target, err)
	}
	if reason := sameContent(ctx, target, kept); reason != "" {
		return false, reason
	}
	gone, err := d.copies.RemoveCopy(ctx, target.copy(), kept.copy())
	if errors.Is(err, downloadpurge.ErrUnsettled) {
		d.b.InvalidatePath(target.abs)
		log.Printf("local: duplicate %q: %v", target.abs, err)
		return false, refusedUnsettled
	}
	if err != nil {
		return false, refusalOf(ctx, target, err)
	}
	d.b.InvalidatePath(target.abs)
	d.purge.forgetTorrent(gone)
	if gone.RowErr != nil {
		log.Printf("local: duplicate %q deleted, its download is not settled: %v", target.abs, gone.RowErr)
		return true, ""
	}
	return false, ""
}

var purgeRefusals = map[downloadpurge.Reason]string{
	downloadpurge.ReasonInUse: refusedDownload, downloadpurge.ReasonActive: refusedDownload, downloadpurge.ReasonMoving: refusedDownload,
	downloadpurge.ReasonPublishing: refusedDownload, downloadpurge.ReasonDriveCopy: refusedDownload,
	downloadpurge.ReasonCacheOnly: refusedCache, downloadpurge.ReasonHardLink: refusedHardLink, downloadpurge.ReasonRemoving: refusedRemoving,
	downloadpurge.ReasonOtherFile: refusedChanged, downloadpurge.ReasonUnknownUse: refusedUnknown, downloadpurge.ReasonDriveBlind: refusedUnknown,
}

// refusalOf translates why the file was left alone.
func refusalOf(ctx context.Context, target *comparedFile, err error) string {
	if ctx.Err() != nil {
		return refusedCancelled
	}
	if errors.Is(err, fs.ErrNotExist) {
		return refusedChanged
	}
	if reason := purgeRefusals[downloadpurge.ReasonOf(err)]; reason != "" {
		return reason
	}
	log.Printf("local: duplicate %q kept: %v", target.abs, err)
	return refusedFailed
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
