package local

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/privateroots"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// Move / rename / copy-and-remove primitives — extracted from local.go.
// LocalMoveEntry handles POST /api/local/move — moves a file or directory
// from one mount to another (or within the same mount). Admin only.
// Body: { srcMount, srcPath, dstMount, dstPath (target directory) }
func LocalMoveEntry(b *lb.Browser, dls *downloads.Store, s *streamer.Streamer, tr *transfer.Tracker) gin.HandlerFunc {
	return func(c *gin.Context) {
		localMoveHandler(c, b, dls, s, tr)
	}
}

func localMoveHandler(c *gin.Context, b *lb.Browser, dls *downloads.Store, s *streamer.Streamer, tr *transfer.Tracker) {
	req, ok := validateMoveRequest(c)
	if !ok {
		return
	}
	// Curtain closed: refuse to move a hidden source (or into a hidden dest path).
	if AbortIfLocalPathHidden(c, s, req.SrcMount, req.SrcPath) {
		return
	}
	if AbortIfLocalPathHidden(c, s, req.DstMount, req.DstPath) {
		return
	}

	if !isAdminMove(c) {
		return
	}
	if !CheckMountAccess(b, c, req.SrcMount) || !CheckMountAccess(b, c, req.DstMount) {
		return
	}

	a := callerAccess(c)
	if !a.allowMove(c.Request.Context(), req) {
		refuseResource(c)
		return
	}
	srcAbs, srcStat, dstAbs, ok := resolveMoveEndpoints(b, c, &req)
	if !ok {
		return
	}

	if isSelfMove(srcStat, srcAbs, dstAbs) {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "cannot move a folder into itself")
		return
	}

	// Refuse to clobber: os.Rename (and the cross-device copy fallback) would
	// silently overwrite/merge an existing item of the same name at the
	// destination — data loss while the UI reports success. Make the caller
	// rename or pick another folder.
	if _, err := os.Stat(dstAbs); err == nil {
		httpshared.RespondErrorMessage(c, http.StatusConflict, "an item with this name already exists at the destination")
		return
	}

	// #nosec G301 -- media/cache dir; 0755 intentional so the media server can read it
	if err := os.MkdirAll(filepath.Dir(dstAbs), 0o755); err != nil {
		httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "create destination directory: "+err.Error())
		return
	}

	// The move is submitted to the bounded transfer pool (waits FIFO for a slot,
	// status 'queued' in the dock) and runs off-request, so a large cross-fs copy
	// (→ GDrive/other disk) neither blocks the request past the reverse-proxy
	// timeout nor thrashes the disk against other transfers. The UI follows
	// progress via the dock and refreshes the listing when the job finishes.
	files, total := CountTree(srcAbs)
	label := filepath.Base(req.SrcPath)
	moved := filepath.Join(req.DstMount, req.DstPath, filepath.Base(req.SrcPath))
	userID, _, _ := auth.UserIDFromCtx(c)
	job := tr.SubmitFor(userID, label, "local-move", files, total, func(job *transfer.Job) {
		if !a.recheckMove(req, srcAbs, dstAbs, srcStat) {
			job.Fail(fs.ErrPermission)
			return
		}
		if err := MoveNewPathJob(srcAbs, dstAbs, srcStat, job, files, total); err != nil {
			job.Fail(err)
			return
		}
		relinkMovedTorrents(dls, s, srcAbs, dstAbs)
		b.InvalidatePath(srcAbs)
		b.InvalidatePath(dstAbs)
		job.Done()
	}, srcAbs, dstAbs)
	c.JSON(http.StatusAccepted, gin.H{"moved": moved, "jobId": job.ID(), "async": true})
}

func validateMoveRequest(c *gin.Context) (moveEntryReq, bool) {
	var req moveEntryReq
	if err := c.ShouldBindJSON(&req); err != nil {
		httpshared.RespondError(c, http.StatusBadRequest, err)
		return req, false
	}
	if req.SrcMount == "" || req.SrcPath == "" || req.DstMount == "" {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "srcMount, srcPath and dstMount are required")
		return req, false
	}
	return req, true
}

func resolveMoveEndpoints(b *lb.Browser, c *gin.Context, req *moveEntryReq) (string, os.FileInfo, string, bool) {
	srcAbs, srcStat, err := resolveSource(b, c, req)
	if err != nil {
		httpshared.RespondError(c, http.StatusBadRequest, err)
		return "", nil, "", false
	}
	dstAbs, err := resolveDest(b, c, req, srcAbs)
	if err != nil {
		httpshared.RespondError(c, http.StatusBadRequest, err)
		return "", nil, "", false
	}
	return srcAbs, srcStat, dstAbs, true
}

func isAdminMove(c *gin.Context) bool {
	if !isAdminCtx(c) {
		httpshared.RespondErrorMessage(c, http.StatusForbidden, "only admins can move between mounts")
		return false
	}
	return true
}

func resolveSource(b *lb.Browser, c *gin.Context, req *moveEntryReq) (string, os.FileInfo, error) {
	// Apply user subpath scoping for mounts like "Meus downloads" where each
	// user sees/writes only their own subdir. The frontend strips the prefix
	// (via StripUserScope in LocalList) so we must re-add it here.
	scopedSrc := b.UserScopedPath(req.SrcMount, req.SrcPath, scopeUser(c))
	srcAbs, err := b.ResolvePath(req.SrcMount, scopedSrc)
	if err != nil {
		return "", nil, fmt.Errorf("source: %w", err)
	}
	if privateroots.Default.Above(srcAbs) {
		return "", nil, fmt.Errorf("source: %w", errHoldsPrivate)
	}
	srcStat, err := os.Stat(srcAbs)
	if err != nil {
		return "", nil, fmt.Errorf("source not found")
	}
	return srcAbs, srcStat, nil
}

func resolveDest(b *lb.Browser, c *gin.Context, req *moveEntryReq, srcAbs string) (string, error) {
	dstDirRel := req.DstPath
	if dstDirRel == "" {
		dstDirRel = "."
	}
	// Apply user subpath scoping for UserSubpath destination mounts.
	scopedDst := b.UserScopedPath(req.DstMount, dstDirRel, scopeUser(c))
	dstDirAbs, err := b.ResolvePath(req.DstMount, scopedDst)
	if err != nil {
		return "", fmt.Errorf("destination: %w", err)
	}
	return filepath.Join(dstDirAbs, filepath.Base(srcAbs)), nil
}

func isSelfMove(srcStat os.FileInfo, srcAbs, dstAbs string) bool {
	return srcStat.IsDir() && strings.HasPrefix(dstAbs+string(filepath.Separator), srcAbs+string(filepath.Separator))
}

// CountTree returns the number of regular files under path and their total byte
// size — file → (1, size); dir → recursive totals. Used to seed a transfer.Job
// (X/Y files, bytes) before a move starts. Best-effort: unreadable entries are
// skipped (the move itself surfaces real errors).
func CountTree(path string) (files int, bytes int64) {
	st, err := os.Lstat(path)
	if err != nil || st.Mode()&os.ModeSymlink != 0 {
		return 0, 0
	}
	if !st.IsDir() {
		return 1, st.Size()
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return 0, 0
	}
	for _, e := range entries {
		f, b := CountTree(filepath.Join(path, e.Name()))
		files += f
		bytes += b
	}
	return files, bytes
}

// reportInstantMove fast-forwards a job by an item's precomputed size — for a
// same-filesystem os.Rename, which is instantaneous (no copy loop to meter).
func reportInstantMove(job *transfer.Job, files int, bytes int64) {
	job.AddBytes(bytes)
	for i := 0; i < files; i++ {
		job.FileDone()
	}
}

type renameEntryReq struct {
	Mount   string `json:"mount"`
	Path    string `json:"path"`
	NewName string `json:"newName"`
}

// LocalRename handles POST /api/local/rename — renames a file or folder in
// place (same parent directory). Same access model as delete: a writable mount
// ("meus downloads") or admin. NewName must be a bare file name (no separators,
// no traversal) and the mount root can't be renamed. Reuses movePath +
// relinkMovedTorrents so a renamed download keeps its torrent link and replays.
func LocalRename(b *lb.Browser, dls *downloads.Store, s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		req, ok := bindRenameReq(c)
		if !ok {
			return
		}
		if !authorizeRename(c, b, s, req) {
			return
		}
		srcAbs, stat, ok := resolveRenameSource(b, c, req)
		if !ok {
			return
		}
		dstAbs, ok := resolveRenameDest(c, srcAbs, req.NewName)
		if !ok {
			return
		}
		if err := movePath(srcAbs, dstAbs, stat); errors.Is(err, ErrMoveDestTaken) {
			httpshared.RespondErrorMessage(c, http.StatusConflict, "an item with this name already exists")
			return
		} else if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "renomear: "+err.Error())
			return
		}
		b.InvalidatePath(srcAbs)
		b.InvalidatePath(dstAbs)
		relinked := relinkMovedTorrents(dls, s, srcAbs, dstAbs)
		c.JSON(http.StatusOK, gin.H{"renamed": filepath.Base(dstAbs), "relinked": relinked})
	}
}

// authorizeRename checks both ends of the rename; false when the answer is
// already written.
func authorizeRename(c *gin.Context, b *lb.Browser, s *streamer.Streamer, req renameEntryReq) bool {
	if AbortIfLocalPathHidden(c, s, req.Mount, req.Path) {
		return false
	}
	if !CheckMountAccess(b, c, req.Mount) || !canModifyMount(c, req.Mount) {
		return false
	}
	dest := filepath.Join(filepath.Dir(req.Path), req.NewName)
	return requireResources(c, resource{req.Mount, req.Path, "rename", true},
		resource{req.Mount, dest, "rename", true}) && !AbortIfLocalPathHidden(c, s, req.Mount, dest)
}

// bindRenameReq parses + validates the rename request (required fields and a
// safe bare name). Writes the 400 and returns ok=false on any problem.
func bindRenameReq(c *gin.Context) (renameEntryReq, bool) {
	var req renameEntryReq
	if err := c.ShouldBindJSON(&req); err != nil {
		httpshared.RespondError(c, http.StatusBadRequest, err)
		return req, false
	}
	if req.Mount == "" || req.Path == "" || req.NewName == "" {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "mount, path and newName are required")
		return req, false
	}
	if !isValidRenameName(req.NewName) {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid name: must not contain slashes or '..'")
		return req, false
	}
	return req, true
}

// resolveRenameSource resolves the source path (scoped + traversal-guarded) and
// stats it. Writes the error response and returns ok=false on failure.
func resolveRenameSource(b *lb.Browser, c *gin.Context, req renameEntryReq) (string, os.FileInfo, bool) {
	srcAbs, err := resolveDeletablePath(b, req.Mount, ScopePath(b, c, req.Mount, req.Path))
	if err != nil {
		if os.IsNotExist(err) {
			httpshared.RespondErrorMessage(c, http.StatusNotFound, errFileOrDirNotFound)
		} else {
			httpshared.RespondError(c, http.StatusBadRequest, err)
		}
		return "", nil, false
	}
	stat, err := os.Stat(srcAbs)
	if err != nil {
		httpshared.RespondErrorMessage(c, http.StatusNotFound, errFileOrDirNotFound)
		return "", nil, false
	}
	return srcAbs, stat, true
}

// resolveRenameDest builds the destination path (same parent dir, new bare
// name) and refuses a no-op or a clobber. ok=false on failure (response sent).
func resolveRenameDest(c *gin.Context, srcAbs, newName string) (string, bool) {
	// Path-injection barrier: only the validated name reaches the Join.
	clean, ok := sanitizeRenameName(newName)
	if !ok {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid name: must not contain slashes or '..'")
		return "", false
	}
	dstAbs := filepath.Join(filepath.Dir(srcAbs), clean)
	if dstAbs == srcAbs {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "new name is the same as the current one")
		return "", false
	}
	if _, err := os.Stat(dstAbs); err == nil {
		httpshared.RespondErrorMessage(c, http.StatusConflict, "an item with this name already exists")
		return "", false
	}
	return dstAbs, true
}

// isValidRenameName reports whether name is a safe bare file name: not empty,
// not a traversal token, and free of path separators. filepath.Base collapses
// any path to its last element, so equality proves there was no separator to
// begin with (covers both / and the OS separator).
func isValidRenameName(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`) {
		return false
	}
	return filepath.Base(name) == name
}

// sanitizeRenameName is the transform form of isValidRenameName: returns the
// validated name that may reach filepath.Join (path-injection barrier).
func sanitizeRenameName(name string) (string, bool) {
	if !isValidRenameName(name) {
		return "", false
	}
	return name, true
}

// movePath moves a file or folder to a free place, even on another filesystem.
func movePath(src, dst string, stat os.FileInfo) error {
	return MoveNewPathJob(src, dst, stat, nil, 0, 0)
}

var movingSources sync.Map

// ErrMoveSourceChanged means the path no longer identifies the planned file.
var ErrMoveSourceChanged = errors.New("move source changed")

// ErrMoveChangedMeanwhile: the source, or its finished copy, changed while the move
// ran. The source stays; what was moved before it is at the destination.
var ErrMoveChangedMeanwhile = errors.New("file changed while it was being moved")

// ErrMoveDestTaken: something is at the destination; nothing was moved.
var ErrMoveDestTaken = errors.New("destination already exists")

// ErrMoveCanceled: the job was canceled and this call left nothing moved, or, when it
// was finishing an earlier run, stopped before the rest of it.
var ErrMoveCanceled = errors.New("move canceled")

// MovePathJob is movePath with transfer-progress reporting. files/bytes are the
// item's precomputed totals, reported in one shot for the instant same-fs rename;
// the cross-device copy fallback meters itself, so those counts are ignored there.
// What is at dst when it starts is taken for an earlier run of the same move, which
// the caller proves first (Resumable); what differs by then is refused. With
// nothing there it is MoveNewPathJob.
func MovePathJob(src, dst string, stat os.FileInfo, job *transfer.Job, files int, bytes int64) error {
	if absent(dst) == nil {
		return MoveNewPathJob(src, dst, stat, job, files, bytes)
	}
	release, err := holdSource(src, stat, job)
	if err != nil {
		return err
	}
	defer release()
	dropFirstName(src, dst)
	if err := os.Rename(src, dst); err == nil {
		reportInstantMove(job, files, bytes)
		return nil
	}
	// If rename fails (e.g. cross-device link), copy and delete (metered).
	if stat.IsDir() {
		return canceled(copyDirAndRemoveJob(src, dst, stat, job))
	}
	return canceled(copyFileAndRemoveJob(src, dst, stat, job))
}

// MoveNewPathJob is MovePathJob for a move that never started: whatever is at dst,
// however late it got there, belongs to someone else (ErrMoveDestTaken).
func MoveNewPathJob(src, dst string, stat os.FileInfo, job *transfer.Job, files int, bytes int64) error {
	release, err := holdSource(src, stat, job)
	if err != nil {
		return err
	}
	defer release()
	err = renameNew(src, dst)
	switch {
	case err == nil:
		reportInstantMove(job, files, bytes)
		return nil
	case errors.Is(err, fs.ErrExist):
		return ErrMoveDestTaken
	}
	return copyNew(src, dst, stat, job)
}

// copyNew copies to a destination that must be free, and removes the source.
// Until the copy is complete the source is whole: whatever stops a canceled move,
// it is one that moved nothing.
func copyNew(src, dst string, stat os.FileInfo, job *transfer.Job) error {
	remote, err := onRemote(filepath.Dir(dst))
	var was os.FileInfo
	if err == nil {
		was, err = os.Stat(src)
	}
	if err != nil && job.Canceled() {
		return ErrMoveCanceled
	}
	if err != nil {
		return err
	}
	c := crossCopy{job: job, remote: remote}
	if stat.IsDir() {
		folder := copiedFolder{crossCopy: c}
		var moved bool
		if moved, err = folder.move(src, dst, stat); moved {
			return err
		}
	} else {
		err = c.copyFirst(src, dst, stat)
	}
	if err != nil && job.Canceled() {
		return ErrMoveCanceled
	}
	if err != nil {
		return taken(err)
	}
	put, err := os.Lstat(dst)
	if err != nil {
		return err
	}
	return c.removeSource(src, dst, was, put)
}

func canceled(err error) error {
	if errors.Is(err, context.Canceled) {
		return ErrMoveCanceled
	}
	return err
}

func taken(err error) error {
	if errors.Is(err, fs.ErrExist) {
		return ErrMoveDestTaken
	}
	return err
}

// renameAbsent looks before it renames: not atomic, for where renameNew cannot be.
func renameAbsent(src, dst string) error {
	if err := absent(dst); err != nil {
		return err
	}
	return os.Rename(src, dst)
}

// holdSource keeps src from being moved twice at once, and checks that it is still
// the planned file and that the job was not canceled: the last thing before the
// move.
func holdSource(src string, stat os.FileInfo, job *transfer.Job) (func(), error) {
	key := filepath.Clean(src)
	if _, busy := movingSources.LoadOrStore(key, struct{}{}); busy {
		return nil, errors.New("source is already moving")
	}
	release := func() { movingSources.Delete(key) }
	current, err := os.Lstat(src)
	switch {
	case err != nil:
	case stat == nil || current.Mode()&os.ModeSymlink != 0 || !os.SameFile(stat, current):
		err = ErrMoveSourceChanged
	case job.Canceled():
		err = ErrMoveCanceled
	}
	if err != nil {
		release()
		return nil, err
	}
	return release, nil
}
