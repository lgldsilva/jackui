package handlers

import (
	"context"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// favoritesBatchMax caps names per favorites batch endpoint (Perf #9).
const favoritesBatchMax = 500

// FavoritesBatchRemove handles POST /api/stream/favorites/batch/remove
// {names:[], hashes?} → {affected,total,failed} — removes MANY favorites in ONE call so
// multi-select delete on FavoritesPage does not fire N DELETE /stream/favorite/:name
// (Perf #9). Empty/whitespace names land in failed; store errors too, and names
// that are of another torrent now. Auth is
// user-scoped (same as the singular DELETE); admin ?all=1 expands scope.
func FavoritesBatchRemove(s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		favs := s.Favorites()
		if favs == nil {
			httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, streamer.ErrFavoritesUnavail)
			return
		}
		var req struct {
			Names  []string          `json:"names"`
			Hashes map[string]string `json:"hashes"` // name → the torrent it is expected to be of
		}
		if err := c.ShouldBindJSON(&req); err != nil || len(req.Names) == 0 {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "names is required")
			return
		}
		if len(req.Names) > favoritesBatchMax {
			httpshared.RespondErrorMessage(c, http.StatusRequestEntityTooLarge, "too many names")
			return
		}
		userID, isAdmin, _ := auth.UserIDFromCtx(c)
		includeAll, reveal := isAdmin && queryBool(c, "all"), middleware.IsRevealHidden(c)
		affected, failed := batchApplyFavorites(c.Request.Context(), req.Names, func(ctx context.Context, name string) error {
			return favs.RemoveFavorite(ctx, streamer.FavoriteRef{Name: name, InfoHash: req.Hashes[name]}, userID, includeAll, reveal)
		})
		c.JSON(http.StatusOK, gin.H{
			"affected": affected,
			"total":    len(req.Names),
			"failed":   failed,
		})
	}
}

// batchApplyFavorites runs apply once per distinct non-blank name.
func batchApplyFavorites(parent context.Context, names []string, apply func(context.Context, string) error) (int, []string) {
	seen := make(map[string]struct{}, len(names))
	affected := 0
	failed := make([]string, 0)
	for _, name := range names {
		// Names are keys: matched byte for byte, never trimmed.
		if strings.TrimSpace(name) == "" {
			failed = append(failed, name)
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		// Each row is written on a ctx detached from the request: a batch cut off by
		// a client disconnect would otherwise leave an arbitrary half applied.
		wctx, cancel := httpshared.DetachedCtx(parent)
		err := apply(wctx, name)
		cancel()
		if err != nil {
			failed = append(failed, name)
			continue
		}
		affected++
	}
	return affected, failed
}

// FavoritesBatchSetFolder handles POST /api/stream/favorites/batch/folder
// {names:[], hashes?, folderId?, toRoot?} → {affected,total,failed} — moves MANY
// favorites into a folder (or root) in ONE call so multi-select move does not
// fire N PATCH /stream/favorite/:name/folder (Perf #9). Same toRoot semantics
// as the singular move endpoint.
func FavoritesBatchSetFolder(s *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		favs := s.Favorites()
		if favs == nil {
			httpshared.RespondErrorMessage(c, http.StatusServiceUnavailable, streamer.ErrFavoritesUnavail)
			return
		}
		var req struct {
			Names    []string          `json:"names"`
			Hashes   map[string]string `json:"hashes"`
			FolderID *int              `json:"folderId"`
			ToRoot   bool              `json:"toRoot"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || len(req.Names) == 0 {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "names is required")
			return
		}
		if len(req.Names) > favoritesBatchMax {
			httpshared.RespondErrorMessage(c, http.StatusRequestEntityTooLarge, "too many names")
			return
		}
		userID, _, _ := auth.UserIDFromCtx(c)
		var folder *int
		if !req.ToRoot {
			folder = req.FolderID
		}
		wctx, cancel := httpshared.DetachedCtx(c.Request.Context())
		defer cancel()
		if err := favs.CheckFolder(wctx, userID, folder); err != nil {
			httpshared.RespondError(c, favoriteFolderStatus(err), err)
			return
		}
		anyKept, reveal := false, middleware.IsRevealHidden(c)
		affected, failed := batchApplyFavorites(c.Request.Context(), req.Names, func(ctx context.Context, name string) error {
			kept, err := favs.MoveFavorite(ctx, userID, streamer.FavoriteRef{Name: name, InfoHash: req.Hashes[name]}, folder, reveal)
			anyKept = anyKept || kept
			return err
		})
		c.JSON(http.StatusOK, gin.H{
			"affected":   affected,
			"total":      len(req.Names),
			"failed":     failed,
			"folderKept": anyKept,
		})
	}
}
