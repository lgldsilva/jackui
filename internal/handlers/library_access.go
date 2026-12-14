package handlers

import (
	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/library"
	"github.com/lgldsilva/jackui/internal/local"
	"strings"
)

// Batch checks by mount so loading Continue Watching does not query the
// database for each title. A failed lookup hides only the affected mount.
func filterLocalLibrary(c *gin.Context, list []library.Entry) []library.Entry {
	s := access.FromContext(c)
	if s == nil {
		return list
	}
	byMount := map[string][]local.Entry{}
	for _, row := range list {
		if m, p, ok := parseLocalInfoHash(row.InfoHash); ok {
			byMount[m] = append(byMount[m], local.Entry{Name: row.InfoHash, Path: p, IsPlayable: true})
		}
	}
	visible := map[string]bool{}
	for m, entries := range byMount {
		markLibraryEntries(c, s, m, entries, visible)
	}
	out := list[:0]
	for _, row := range list {
		if !strings.HasPrefix(row.InfoHash, "local-") || visible[row.InfoHash] {
			out = append(out, row)
		}
	}
	return out
}

func markLibraryEntries(c *gin.Context, s *access.Service, mount string, entries []local.Entry, visible map[string]bool) {
	claims, ok := auth.ClaimsFromCtx(c)
	if !ok || s.Browser == nil || !s.Browser.UserCanAccess(claims.Username, mount) {
		return
	}
	owner := 0
	if s.Browser.IsUserSubpath(mount) {
		owner = claims.UserID
	}
	rows, err := s.FilterTree(c.Request.Context(), claims.UserID, owner, mount, entries)
	if err != nil {
		return
	}
	for _, e := range rows {
		if e.IsPlayable && access.SafeLocalPath(s.Browser, claims.Username, mount, e.Path) {
			visible[e.Name] = true
		}
	}
}
