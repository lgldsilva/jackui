package access

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/lgldsilva/jackui/internal/config"
)

// The *arr tree (Sonarr/Radarr) belongs to everybody: it has no per-account
// root. An account writes there when it could use the RPC session that feeds
// it and no folder touching the destination says otherwise. A torrent creates
// arbitrary descendants once its metadata arrives, so "may write here" has to
// mean "may write anything inside".

// commonWrite is one account asking to fill the folder at target.
type commonWrite struct {
	uid      int
	username string
	target   string // absolute, as written
}

func usesArr(perms map[string]bool) bool {
	return perms[Downloads] && perms[Stream] && perms[Files]
}

func (s *Service) commonDestination(ctx context.Context, w commonWrite) (bool, error) {
	// The roots first, then the target: a wedged mount then costs one bounded
	// wait.
	if s.Browser != nil {
		for _, p := range append(mountPaths(s.Browser.Config()), w.target) {
			if err := answering(absPath(p)); err != nil {
				return false, err
			}
		}
	}
	if ok, err := s.clearOfPeople(ctx, w); err != nil || !ok {
		return false, err
	}
	if s.Browser == nil {
		return true, nil
	}
	for _, m := range s.Browser.Config() {
		if ok, err := s.mountWritable(ctx, w, m); err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

// clearOfPeople: moving files around changes what the recipients of a share
// see, and the default download root holds one folder per account.
func (s *Service) clearOfPeople(ctx context.Context, w commonWrite) (bool, error) {
	var sharing bool
	err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM shares WHERE owner_id=$1)`, w.uid).Scan(&sharing)
	if err != nil || sharing {
		return false, err
	}
	if s.DownloadDir == "" {
		return true, nil
	}
	root, target := realPath(absPath(s.DownloadDir)), realPath(w.target)
	if inner, err := filepath.Rel(target, root); err == nil && filepath.IsLocal(inner) {
		return false, nil // the download root itself, or a tree holding it
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || !filepath.IsLocal(rel) {
		return true, nil
	}
	first, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
	var personal bool
	err = s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE username=$1)`, first).Scan(&personal)
	return err == nil && !personal, err
}

// mountWritable is one mount's say over the folder; a mount that neither holds
// it nor sits inside it has none.
func (s *Service) mountWritable(ctx context.Context, w commonWrite, m config.ExternalMount) (bool, error) {
	if !overlaps(w.target, m.Path) {
		return true, nil
	}
	if m.UserSubpath || !m.VisibleTo(w.username) {
		return false, nil
	}
	rel, err := filepath.Rel(realPath(absPath(m.Path)), realPath(w.target))
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		rel = "" // the mount is the folder itself or sits inside it
	}
	rules, err := s.rulesFor(ctx, w.uid, 0, m.Name)
	if err != nil {
		return false, err
	}
	rel = filepath.ToSlash(rel)
	// A torrent creates files and writes over the ones already there.
	return rules.allowedThroughout(rel, "create") && rules.allowedThroughout(rel, "edit"), nil
}

// allowedThroughout: action is allowed at dir and nothing below denies it.
func (rules folderRules) allowedThroughout(dir, action string) bool {
	if !rules.allowed(dir, action, true) {
		return false
	}
	return !slices.ContainsFunc(rules, func(r folderRule) bool {
		return r.Deny && r.Path != dir && within(dir, r.Path) && slices.Contains(r.Actions, action)
	})
}
