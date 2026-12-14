package access

import (
	"io/fs"
	"path"
	"slices"
	"strings"
	"unicode"

	"github.com/lgldsilva/jackui/internal/local"
)

// OwnerID=0 denotes the common area. A private subtree belongs to a stable
// account id; its recipient never gets to supply a filesystem username.
type folderRule struct {
	ID      int64    `json:"id"`
	OwnerID int      `json:"ownerId"`
	UserID  int      `json:"userId"`
	Mount   string   `json:"mount"`
	Path    string   `json:"path"`
	Actions []string `json:"actions"`
	Deny    bool     `json:"deny"`
	Key     string   `json:"-"`
}
type folderRules []folderRule

func validFolderPath(p string) bool {
	return p == "" || (p != "." && fs.ValidPath(p) && !strings.Contains(p, "\\") && strings.IndexFunc(p, unicode.IsControl) < 0)
}

func within(dir, p string) bool {
	return dir == "" || dir == p || strings.HasPrefix(p, dir+"/")
}

// Most-specific ancestor wins independently for each action. A deny at
// the same depth always wins, regardless of database iteration order.
func (rules folderRules) allowed(p, action string, fallback bool) bool {
	if !validFolderPath(p) {
		return false
	}
	best := -1
	for _, rule := range rules {
		n := len(rule.Path)
		if n < best || !within(rule.Path, p) || !slices.Contains(rule.Actions, action) {
			continue
		}
		if n > best || rule.Deny {
			best = n
			fallback = !rule.Deny
		}
	}
	return fallback
}

func (rules folderRules) visible(dir string, entries []local.Entry) []local.Entry {
	out := make([]local.Entry, 0, len(entries))
	for _, e := range entries {
		p := path.Join(dir, e.Name)
		if !rules.allowed(p, "list", true) {
			continue
		}
		if e.IsPlayable && !rules.allowed(p, "play", true) {
			e.IsPlayable = false
		}
		if e.IsDir && len(rules) > 0 {
			e.ChildCount = 0
			e.Incomplete = false
			e.Locked = false
		}
		out = append(out, e)
	}
	return out
}

func (rules folderRules) visibleTree(entries []local.Entry) []local.Entry {
	out := make([]local.Entry, 0, len(entries))
	for _, e := range entries {
		if !rules.listable(e.Path) {
			continue
		}
		if !rules.allowed(e.Path, Play, true) {
			e.IsPlayable = false
		}
		if len(rules) > 0 && e.IsDir {
			e.ChildCount = 0
			e.Incomplete = false
			e.Locked = false
		}
		out = append(out, e)
	}
	return out
}

func (rules folderRules) listable(p string) bool {
	if !validFolderPath(p) || !rules.allowed("", "list", true) {
		return false
	}
	for p != "" && p != "." {
		if !rules.allowed(p, "list", true) {
			return false
		}
		p = path.Dir(p)
	}
	return true
}
