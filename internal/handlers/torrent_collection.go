package handlers

import (
	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

// heldOnly keeps the items whose torrent the caller's account may reach into
// (access.TorrentFilter: one read for the whole batch). With the policy off
// the list comes back as it was.
func heldOnly[T any](c *gin.Context, items []T, hash func(T) string) []T {
	if access.FromContext(c) == nil {
		return items
	}
	held := access.TorrentFilter(c)
	out := make([]T, 0, len(items))
	for _, item := range items {
		if held(hash(item)) {
			out = append(out, item)
		}
	}
	return out
}

// batchCacheControl: an answer narrowed to one account's collection is that
// account's alone.
func batchCacheControl(c *gin.Context) string {
	if access.FromContext(c) != nil {
		return "private, no-store"
	}
	return httpshared.CachePublicDay
}
