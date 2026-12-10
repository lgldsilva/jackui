package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lb "github.com/lgldsilva/jackui/internal/local"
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
	if abortIfEncryptionUnavailable(c, b, req.SrcMount, req.DstMount) {
		return
	}
	srcAbs, srcStat, dstAbs, ok := resolveMoveEndpoints(b, c, &req)
	if !ok {
		return
	}

	if isSelfMove(srcStat.IsDir, srcAbs, dstAbs) {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, "cannot move a folder into itself")
		return
	}

	// Refuse to clobber: os.Rename (and the cross-device copy fallback) would
	// silently overwrite/merge an existing item of the same name at the
	// destination — data loss while the UI reports success. Make the caller
	// rename or pick another folder.
	if _, err := b.StatPath(dstAbs); err == nil {
		httpshared.RespondErrorMessage(c, http.StatusConflict, "an item with this name already exists at the destination")
		return
	}

	// MkdirPath creates protected parents on an encrypted destination.
	if err := b.MkdirPath(filepath.Dir(dstAbs)); err != nil {
		httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "create destination directory: "+PublicFSError(b, err, dstAbs).Error())
		return
	}

	// The move is submitted to the bounded transfer pool (waits FIFO for a slot,
	// status 'queued' in the dock) and runs off-request, so a large cross-fs copy
	// (→ GDrive/other disk) neither blocks the request past the reverse-proxy
	// timeout nor thrashes the disk against other transfers. The UI follows
	// progress via the dock and refreshes the listing when the job finishes.
	files, total := CountTreeFor(b, srcAbs)
	label := filepath.Base(req.SrcPath)
	moved := filepath.Join(req.DstMount, req.DstPath, filepath.Base(req.SrcPath))
	userID, _, _ := auth.UserIDFromCtx(c)
	job := tr.SubmitFor(userID, label, "local-move", files, total, func(job *transfer.Job) {
		// The destination's encryption decides the transform (seal, decrypt,
		// namespace rename or plain move); see TransferPathJob.
		if err := TransferPathJob(job.Context(), b, srcAbs, dstAbs, job); err != nil {
			job.Fail(PublicFSError(b, err, srcAbs, dstAbs))
			return
		}
		relinkMovedTorrents(dls, s, srcAbs, dstAbs)
		b.InvalidatePath(srcAbs)
		b.InvalidatePath(dstAbs)
		job.Done()
	})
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

func resolveMoveEndpoints(b *lb.Browser, c *gin.Context, req *moveEntryReq) (string, lb.PathInfo, string, bool) {
	srcAbs, srcStat, err := resolveSource(b, c, req)
	if err != nil {
		httpshared.RespondError(c, http.StatusBadRequest, err)
		return "", lb.PathInfo{}, "", false
	}
	dstAbs, err := resolveDest(b, c, req, srcAbs)
	if err != nil {
		httpshared.RespondError(c, http.StatusBadRequest, err)
		return "", lb.PathInfo{}, "", false
	}
	return srcAbs, srcStat, dstAbs, true
}

func isAdminMove(c *gin.Context) bool {
	claims, _ := auth.ClaimsFromCtx(c)
	if claims == nil || claims.Role != auth.RoleAdmin {
		httpshared.RespondErrorMessage(c, http.StatusForbidden, "only admins can move between mounts")
		return false
	}
	return true
}

func resolveSource(b *lb.Browser, c *gin.Context, req *moveEntryReq) (string, lb.PathInfo, error) {
	// Apply user subpath scoping for mounts like "Meus downloads" where each
	// user sees/writes only their own subdir. The frontend strips the prefix
	// (via StripUserScope in LocalList) so we must re-add it here.
	scopedSrc := b.UserScopedPath(req.SrcMount, req.SrcPath, scopeUser(c))
	srcAbs, err := b.ResolvePath(req.SrcMount, scopedSrc)
	if err != nil {
		return "", lb.PathInfo{}, fmt.Errorf("source: %w", err)
	}
	// StatPath goes through the name layer on an encrypted mount, where the
	// plaintext path does not exist on disk.
	srcStat, err := b.StatPath(srcAbs)
	if err != nil {
		return "", lb.PathInfo{}, fmt.Errorf("source not found")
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

func isSelfMove(srcIsDir bool, srcAbs, dstAbs string) bool {
	return srcIsDir && strings.HasPrefix(dstAbs+string(filepath.Separator), srcAbs+string(filepath.Separator))
}

// CountTree returns the number of regular files under path and their total byte
// size — file → (1, size); dir → recursive totals. Used to seed a transfer.Job
// (X/Y files, bytes) before a move starts. Best-effort: unreadable entries are
// skipped (the move itself surfaces real errors).
func CountTree(path string) (files int, bytes int64) {
	st, err := os.Stat(path)
	if err != nil {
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

// renameAllowed runs the rename's access checks and answers a refusal.
func renameAllowed(c *gin.Context, b *lb.Browser, s *streamer.Streamer, req renameEntryReq) bool {
	if AbortIfLocalPathHidden(c, s, req.Mount, req.Path) {
		return false
	}
	if !CheckMountAccess(b, c, req.Mount) || !canModifyMount(c, req.Mount) {
		return false
	}
	// A write share must cover the entry AND its parent (the new name lives
	// there), so a recipient can rename inside a grant but not its root.
	if !authorizeSharedWrite(c, req.Mount, req.Path, path.Join(path.Dir(req.Path), req.NewName)) {
		return false
	}
	return !abortIfEncryptionUnavailable(c, b, req.Mount)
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
		if !renameAllowed(c, b, s, req) {
			return
		}
		srcAbs, ok := resolveRenameSource(b, c, req)
		if !ok {
			return
		}
		dstAbs, ok := resolveRenameDest(c, b, srcAbs, req.NewName)
		if !ok {
			return
		}
		// Same parent, same mount: a plain rename, or a namespace rename on an
		// encrypted mount (only the entry's own protected name changes).
		if err := renameInPlace(c.Request.Context(), b, srcAbs, dstAbs); err != nil {
			if errors.Is(err, lb.ErrRenameNeedsCopy) {
				httpshared.RespondErrorMessage(c, http.StatusConflict, msgRenameNeedsMigration)
				return
			}
			httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "renomear: "+PublicFSError(b, err, srcAbs).Error())
			return
		}
		b.InvalidatePath(srcAbs)
		b.InvalidatePath(dstAbs)
		relinked := relinkMovedTorrents(dls, s, srcAbs, dstAbs)
		c.JSON(http.StatusOK, gin.H{"renamed": filepath.Base(dstAbs), "relinked": relinked})
	}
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
func resolveRenameSource(b *lb.Browser, c *gin.Context, req renameEntryReq) (string, bool) {
	// resolveDeletablePath already proved the source exists (through the name
	// layer on an encrypted mount).
	srcAbs, err := resolveDeletablePath(b, req.Mount, ScopePath(b, c, req.Mount, req.Path))
	if err != nil {
		if os.IsNotExist(err) {
			httpshared.RespondErrorMessage(c, http.StatusNotFound, errFileOrDirNotFound)
		} else {
			httpshared.RespondError(c, http.StatusBadRequest, err)
		}
		return "", false
	}
	return srcAbs, true
}

// resolveRenameDest builds the destination path (same parent dir, new bare
// name) and refuses a no-op or a clobber. ok=false on failure (response sent).
func resolveRenameDest(c *gin.Context, b *lb.Browser, srcAbs, newName string) (string, bool) {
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
	if _, err := b.StatPath(dstAbs); err == nil {
		httpshared.RespondErrorMessage(c, http.StatusConflict, errNameExists)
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

// movePath handles moving files and directories, even across different filesystems/mounts.
func movePath(src, dst string, stat os.FileInfo) error {
	return MovePathJob(src, dst, stat, nil, 0, 0)
}

// MovePathJob is movePath with transfer-progress reporting. files/bytes are the
// item's precomputed totals, reported in one shot for the instant same-fs rename;
// the cross-device copy fallback meters itself, so those counts are ignored there.
func MovePathJob(src, dst string, stat os.FileInfo, job *transfer.Job, files int, bytes int64) error {
	if err := os.Rename(src, dst); err == nil {
		reportInstantMove(job, files, bytes)
		return nil
	}
	// If rename fails (e.g. cross-device link), copy and delete (metered).
	if stat.IsDir() {
		return copyDirAndRemoveJob(src, dst, stat, job)
	}
	return copyFileAndRemoveJob(src, dst, stat, job)
}

func copyFileAndRemove(src, dst string, stat os.FileInfo) error {
	return copyFileAndRemoveJob(src, dst, stat, nil)
}

func copyFileAndRemoveJob(src, dst string, stat os.FileInfo, job *transfer.Job) error {
	// Resume: if the destination already has this file with the SAME size, a
	// previous transfer already copied it (it was interrupted later, midway
	// through the batch). Skip the copy — count it in the progress (without
	// inflating the rate) and remove the source. This is what makes move/promote
	// resumable without re-copying what is already done. Safe against unrelated
	// same-size decoys: a FRESH move never gets here — the local-move handler
	// refuses an existing destination (409) and the promote planner rejects
	// existing destinations unless a pending intent owns the pair.
	if di, err := os.Stat(dst); err == nil && !di.IsDir() && di.Size() == stat.Size() {
		job.AddSkipped(stat.Size())
		job.FileDone()
		return os.Remove(src)
	}
	// #nosec G304 -- path validated by Browser.ResolvePath (traversal/symlink guard) or derived from internal hash/config
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	// Atomic copy: write to a scratch file, fsync, close, THEN rename onto the
	// final name. A kill -9 / power loss mid-copy can only ever leave the
	// scratch file — never a truncated dst that a later same-size resume check
	// could pass off as "already copied" while the source is deleted.
	partial := dst + ".partial"
	// #nosec G304 -- path validated by Browser.ResolvePath (traversal/symlink guard) or derived from internal hash/config
	out, err := os.OpenFile(partial, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, stat.Mode())
	if err != nil {
		return err
	}

	if _, err = io.Copy(out, transfer.ProgressReader(in, job.AddBytesFunc())); err != nil {
		_ = out.Close()
		_ = os.Remove(partial)
		return err
	}
	// Flush to disk BEFORE the rename: once dst exists under its final name the
	// source is about to go away, so every byte must already be durable.
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(partial)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(partial)
		return err
	}
	// The scratch file lives in dst's directory, so this rename is always
	// same-filesystem and cannot fail with EXDEV.
	if err := os.Rename(partial, dst); err != nil {
		_ = os.Remove(partial)
		return err
	}
	// Preserve the original mtime — os.Rename keeps it, but this cross-device
	// fallback (→ rclone/GDrive, other disk) would otherwise stamp "now",
	// breaking date sort and mtime-based scans.
	_ = os.Chtimes(dst, stat.ModTime(), stat.ModTime())
	job.FileDone()
	return os.Remove(src)
}

func copyDirAndRemove(src, dst string, stat os.FileInfo) error {
	return copyDirAndRemoveJob(src, dst, stat, nil)
}

func copyDirAndRemoveJob(src, dst string, stat os.FileInfo, job *transfer.Job) error {
	if err := os.MkdirAll(dst, stat.Mode()); err != nil {
		return err
	}

	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		srcPath := filepath.Join(src, entry.Name())
		dstPath := filepath.Join(dst, entry.Name())

		info, err := entry.Info()
		if err != nil {
			return err
		}

		if entry.IsDir() {
			if err := copyDirAndRemoveJob(srcPath, dstPath, info, job); err != nil {
				return err
			}
		} else {
			if err := copyFileAndRemoveJob(srcPath, dstPath, info, job); err != nil {
				return err
			}
		}
	}

	// Preserve the directory's mtime too (see copyFileAndRemove).
	_ = os.Chtimes(dst, stat.ModTime(), stat.ModTime())
	// After recursive copying, remove the source directory completely
	return os.RemoveAll(src)
}

// msgRenameNeedsMigration answers a rename of a legacy (not yet migrated)
// entry on an encrypted mount: renaming it means sealing a copy, which is a
// transfer job (move), never a synchronous request.
const msgRenameNeedsMigration = "this item is not encrypted yet: run the encryption migration (or move it) before renaming"

// renameInPlace renames within one parent directory. On an encrypted mount it
// is only ever the namespace rename; a legacy entry is refused with
// lb.ErrRenameNeedsCopy instead of falling back to a full copy.
func renameInPlace(ctx context.Context, b *lb.Browser, src, dst string) error {
	if _, enc := b.EncryptedMountOf(src); enc {
		return b.RenameEncrypted(src, dst)
	}
	return TransferPathJob(ctx, b, src, dst, nil)
}
