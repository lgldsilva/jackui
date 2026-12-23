package downloadpurge

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/lgldsilva/jackui/internal/downloads"
)

// cacheUse tells which file of the piece cache an unfinished row of any torrent has
// or will have there. The row says nothing about it, and torrents of the same name
// share the files their layouts have in common.
type cacheUse struct {
	rows  []downloads.Download // not in the two below yet
	files map[string]int       // by path, to a row
	names map[string]int       // the whole torrent, when its metainfo is not known
}

// of returns the row that uses path (0: none), which is below dataDir, or "".
func (c *cacheUse) of(path string, r *dataRefs) int {
	if path == "" {
		return 0
	}
	c.index(r)
	whole := strings.TrimSuffix(path, partSuffix)
	rel, _ := filepath.Rel(filepath.Clean(r.p.dataDir), whole)
	top, _, _ := strings.Cut(rel, string(filepath.Separator))
	for _, id := range []int{c.files[path], c.files[whole], c.names[top]} {
		if id != 0 {
			return id
		}
	}
	return 0
}

func (c *cacheUse) index(r *dataRefs) {
	if c.files == nil {
		c.files, c.names = map[string]int{}, map[string]int{}
	}
	for _, d := range c.rows {
		meta := r.metainfo(d)
		if meta == nil {
			c.names[d.Name] = d.ID
			continue
		}
		index := meta.resolve(d.FileIndex)
		if index < 0 {
			index = downloads.FileIndexWholeTorrent
		}
		for _, f := range meta.cachedFiles(r.p.dataDir, index) {
			if !f.part {
				c.files[f.path] = d.ID
			}
		}
	}
	c.rows = nil
}

// favoriteKey is a user's view of a torrent: their own favourite does not count.
func favoriteKey(d downloads.Download) string {
	return fmt.Sprintf("%d|%s", d.UserID, strings.ToLower(d.InfoHash))
}
