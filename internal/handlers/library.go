package handlers

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/library"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// LibraryList handles GET /api/library — user's playback history (most recent first).
// Admin with ?all=1 sees everyone's entries. Entries tied to a hidden favourite
// folder are dropped unless the request opened the curtain (X-JackUI-Reveal-Hidden).
func LibraryList(lib *library.Store, s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, isAdmin, _ := auth.UserIDFromCtx(c)
		includeAll := isAdmin && queryBool(c, "all")
		limit := 0
		if l := c.Query("limit"); l != "" {
			if n, err := strconv.Atoi(l); err == nil && n > 0 {
				limit = n
			}
		}
		list, err := lib.List(c.Request.Context(), userID, includeAll, limit)
		if httpshared.AbortIfClientGone(c, err) {
			return
		}
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		if list, err = dropHiddenEntries(c, s, list, userID, includeAll); abortIfNoCurtain(c, err) {
			return
		}
		c.JSON(http.StatusOK, list)
	}
}

// LibraryGetByHash handles GET /api/library/hash/:hash — O(1) lookup used by
// the player to restore resume position. Avoids the O(n) libraryList({limit:100})
// scan that silently missed titles past the first hundred.
//
// Same visibility as LibraryList: incognito rows stay out of the normal
// session, and hidden favourite / local-curtain hashes 404 (not 403) so a
// leaked infoHash cannot probe the curtain.
func LibraryGetByHash(lib *library.Store, s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		hash := strings.TrimSpace(c.Param("hash"))
		if hash == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrInvalidID)
			return
		}
		userID, _, _ := auth.UserIDFromCtx(c)
		entry, err := lib.GetByHashPublic(c.Request.Context(), userID, hash)
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		entry, err = visibleLibraryEntry(c, s, userID, entry)
		if abortIfNoCurtain(c, err) {
			return
		}
		if entry == nil {
			httpshared.RespondErrorMessage(c, http.StatusNotFound, ErrNotFound)
			return
		}
		c.JSON(http.StatusOK, entry)
	}
}

// visibleLibraryEntry applies the same hidden-curtain filters as LibraryList
// (without ?all=1) to a single row. nil in or filtered out → nil.
//
// includeAll is always false: this helper is the player's own-user resume
// lookup. Passing isAdmin here used to union every user's hidden-folder
// hashes, so an admin 404'd their own resume when anyone else hid the torrent.
func visibleLibraryEntry(c *gin.Context, s *streamer.Streamer, userID int, entry *library.Entry) (*library.Entry, error) {
	if entry == nil {
		return nil, nil
	}
	list, err := dropHiddenEntries(c, s, []library.Entry{*entry}, userID, false)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// dropHiddenEntries applies both curtains, the favourites' and the local paths'.
func dropHiddenEntries(c *gin.Context, s *streamer.Streamer, list []library.Entry, userID int, includeAll bool) ([]library.Entry, error) {
	if len(list) == 0 {
		return list, nil // nothing to hide: whether it can be told does not matter
	}
	curtain, err := hiddenCurtain(c, s, userID, includeAll)
	if err != nil {
		return nil, err
	}
	return dropHiddenLocalLibrary(c, s, dropHiddenLibrary(list, curtain), userID)
}

// LibraryGet handles GET /api/library/:id — same visibility as LibraryGetByHash:
// hidden favourite / local-curtain entries 404 (not 403) so a leaked id cannot
// probe the curtain either. The curtain check is own-user (visibleLibraryEntry
// always uses includeAll=false), matching how the player's resume lookup works.
func LibraryGet(lib *library.Store, s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrInvalidID)
			return
		}
		userID, isAdmin, _ := auth.UserIDFromCtx(c)
		includeAll := isAdmin
		entry, err := lib.GetByID(c.Request.Context(), id, userID, includeAll)
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		entry, err = visibleLibraryEntry(c, s, userID, entry)
		if abortIfNoCurtain(c, err) {
			return
		}
		if entry == nil {
			httpshared.RespondErrorMessage(c, http.StatusNotFound, ErrNotFound)
			return
		}
		c.JSON(http.StatusOK, entry)
	}
}

// LibraryUpdateResume handles PATCH /api/library/:id with body {resumeSeconds, durationSeconds}.
// Called periodically by the player to persist playback position.
func LibraryUpdateResume(lib *library.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrInvalidID)
			return
		}
		var req struct {
			ResumeSeconds   float64 `json:"resumeSeconds"`
			DurationSeconds float64 `json:"durationSeconds"`
			FileIndex       *int    `json:"fileIndex"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			httpshared.RespondError(c, http.StatusBadRequest, err)
			return
		}
		// Pointer so an omitted fileIndex stays -1 (don't touch the column).
		fileIndex := -1
		if req.FileIndex != nil {
			fileIndex = *req.FileIndex
		}
		// Incognito entries still track resume progress — the entry is already
		// flagged incognito=1 and excluded from normal listings; saving position
		// allows the user to resume within their incognito session. A normal
		// entry is out of reach from there (ResumeInput.Incognito).
		userID, isAdmin, _ := auth.UserIDFromCtx(c)
		// Detached: the player PATCHes on unmount, so a hard tab close must not
		// drop the last position.
		ctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		if err := lib.UpdateResume(ctx, library.ResumeInput{
			ID: id, UserID: userID, Position: req.ResumeSeconds, Duration: req.DurationSeconds,
			FileIndex: fileIndex, IncludeAll: isAdmin, Incognito: middleware.IsIncognito(c),
		}); err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "saved"})
	}
}

// LibraryProgress handles PUT /api/library/progress with body
// {infoHash, fileIndex, position, duration} — the native-client counterpart
// of LibraryUpdateResume: it keys on the infoHash instead of the library row
// ID and upserts (issue #201). The watched flag flips at position ≥ 90% of
// duration.
func LibraryProgress(lib *library.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		in, ok := progressRequest(c)
		if !ok {
			return
		}
		userID, _, _ := auth.UserIDFromCtx(c)
		// Detached: native clients save-and-close on exit; a hard close must
		// not drop the heartbeat (same contract as LibraryUpdateResume).
		ctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		if err := lib.UpdateProgressByHash(ctx, userID, in); err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "saved"})
	}
}

// progressRequest reads a progress heartbeat; when it is not acceptable the
// answer has already been written.
func progressRequest(c *gin.Context) (library.ProgressInput, bool) {
	var req struct {
		InfoHash  string  `json:"infoHash"`
		FileIndex *int    `json:"fileIndex"`
		Position  float64 `json:"position"`
		Duration  float64 `json:"duration"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, httpshared.ErrInvalidData)
		return library.ProgressInput{}, false
	}
	if strings.TrimSpace(req.InfoHash) == "" {
		httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrInfoHashRequired)
		return library.ProgressInput{}, false
	}
	// Saving progress creates the library row it does not find: an account
	// held to its collection must not grow it this way.
	if !access.TorrentAllowed(c, strings.TrimSpace(req.InfoHash)) {
		httpshared.RespondErrorMessage(c, http.StatusForbidden, "permission denied")
		return library.ProgressInput{}, false
	}
	// Pointer so an omitted fileIndex stays -1 (keep the stored value).
	fileIndex := -1
	if req.FileIndex != nil {
		fileIndex = *req.FileIndex
	}
	return library.ProgressInput{InfoHash: req.InfoHash, FileIndex: fileIndex, Position: req.Position, Duration: req.Duration, Incognito: middleware.IsIncognito(c)}, true
}

// LibraryDeleteAll handles DELETE /api/library — clears the caller's whole
// Continue-Watching list. Honors ?all=1 for admins to wipe across users.
func LibraryDeleteAll(lib *library.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, isAdmin, _ := auth.UserIDFromCtx(c)
		includeAll := isAdmin && queryBool(c, "all")
		n, err := lib.DeleteAll(c.Request.Context(), userID, includeAll)
		if err != nil {
			httpshared.RespondError(c, http.StatusInternalServerError, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"deleted": n})
	}
}

// LibraryDelete handles DELETE /api/library/:id
func LibraryDelete(lib *library.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, ErrInvalidID)
			return
		}
		userID, isAdmin, _ := auth.UserIDFromCtx(c)
		if err := lib.Delete(c.Request.Context(), id, userID, isAdmin); err != nil {
			RespondStoreError(c, err, library.ErrNotFound)
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "deleted"})
	}
}
