package access

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/privateroots"
)

// Work that runs without a request — a promotion resumed after a restart, a
// publication taken from the queue — has no session to judge. It is judged by
// the account as it is now. Each answer carries an error for "could not tell",
// which callers treat as "not now", never as "no".

// unattended returns the account's view under an active policy. active=false
// means the policy is off and nothing here applies.
func (s *Service) unattended(ctx context.Context, uid int) (View, bool, error) {
	st, err := s.State(ctx)
	if err != nil || !st.Active {
		return View{}, false, err
	}
	view, err := s.ViewFor(ctx, uid, false)
	if errors.Is(err, ErrNotFound) {
		return View{Permissions: permissionsNone()}, true, nil // deleted account
	}
	return view, err == nil, err
}

// TransferAllowed asks what the route that left the promotion pending asks
// (POST /api/downloads/:id/promote, /api/downloads/promote): the downloads
// permission, and no folder rule scoping the account (a promotion names paths
// on disk, which folder rules cannot follow).
func (s *Service) TransferAllowed(ctx context.Context, uid int) (bool, error) {
	view, active, err := s.unattended(ctx, uid)
	if err != nil || !active {
		return err == nil, err
	}
	if !view.Permissions[Downloads] {
		return false, nil
	}
	restricted, err := s.HasRules(ctx, uid)
	return err == nil && !restricted, err
}

// AutoDownloadAllowed asks whether a watchlist may queue a download for its
// owner: what keeping the list and adding the download by hand both ask. The
// row it creates is part of the owner's collection, so it is never queued for
// an account that could not have queued it.
func (s *Service) AutoDownloadAllowed(ctx context.Context, uid int) (bool, error) {
	view, active, err := s.unattended(ctx, uid)
	if err != nil || !active {
		return err == nil, err
	}
	return view.Permissions[Lists] && view.Permissions[Downloads], nil
}

// DriveAllowed asks whether the account may publish to Drive at all. The
// destination grant is somebody else's question (publicationdrive).
func (s *Service) DriveAllowed(ctx context.Context, uid int) (bool, error) {
	view, active, err := s.unattended(ctx, uid)
	if err != nil || !active {
		return err == nil, err
	}
	return view.Permissions[Drive], nil
}

// DriveSourceAllowed adds the folder rules for a publication read from a file
// on this node's disks (a completed download, wherever it was moved since).
// Without a path there is no folder to judge, and the answer is no.
func (s *Service) DriveSourceAllowed(ctx context.Context, uid int, abs string) (bool, error) {
	view, active, err := s.unattended(ctx, uid)
	if err != nil || !active {
		return err == nil, err
	}
	if !view.Permissions[Drive] || abs == "" {
		return false, nil
	}
	return s.folderAction(ctx, uid, abs, Drive)
}

// ExportAllowed asks whether the account may keep a copy of the file at abs, a
// finished download on this node's disks: what GET /api/local/file?download=1
// asks about the same file.
func (s *Service) ExportAllowed(ctx context.Context, uid int, abs string) (bool, error) {
	view, active, err := s.unattended(ctx, uid)
	if err != nil || !active {
		return err == nil, err
	}
	if !view.Permissions[Export] || abs == "" {
		return false, nil
	}
	for _, action := range []string{Export, Play} {
		if ok, err := s.folderAction(ctx, uid, abs, action); err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

// statBounded is replaced in tests to stand in for a mount that hangs.
var statBounded = boundedfs.Default.Stat

// answering fails for a path whose disk does not answer in time (a wedged
// rclone or FUSE mount). Whoever asks here runs one job at a time: it must
// hear "could not tell" and move on, not wait behind the mount.
func answering(p string) error {
	if _, err := statBounded(p); errors.Is(err, boundedfs.ErrTimeout) {
		return fmt.Errorf("mount not answering: %w", err)
	}
	return nil
}

// folderAsk is one account asking to do action with the file at target.
type folderAsk struct {
	uid      int
	username string
	target   string // absolute, links followed
	action   string
}

// folderAction applies the folder rules of every mount that holds abs. A file
// outside the mounts has no rule that could name it; one inside a mount the
// account does not see, or in somebody else's personal folder, is refused.
func (s *Service) folderAction(ctx context.Context, uid int, abs, action string) (bool, error) {
	if s.Browser == nil {
		return true, nil
	}
	mounts := s.Browser.Config()
	// The roots first, then the file: a wedged mount then costs one bounded
	// wait however many of its files are asked about.
	for _, p := range append(mountPaths(mounts), abs) {
		if err := answering(absPath(p)); err != nil {
			return false, err
		}
	}
	ask := folderAsk{uid: uid, target: realPath(absPath(abs)), action: action}
	if err := s.DB.QueryRowContext(ctx, `SELECT username FROM users WHERE id=$1`, uid).Scan(&ask.username); err != nil {
		return false, err
	}
	private := privateroots.Default.Holds(ask.target) || privateroots.Default.Holds(absPath(abs))
	for _, m := range mounts {
		if own := m.UserSubpath && privateroots.Default.Is(m.Path); private && !own {
			continue // a mount above it never shows the file: it has no say
		}
		if ok, err := s.mountAction(ctx, ask, m); err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

func mountPaths(mounts []config.ExternalMount) []string {
	paths := make([]string, 0, len(mounts)+1)
	for _, m := range mounts {
		paths = append(paths, m.Path)
	}
	return paths
}

// mountAction is one mount's say; a mount that does not hold the file has none.
func (s *Service) mountAction(ctx context.Context, ask folderAsk, m config.ExternalMount) (bool, error) {
	base := realPath(absPath(m.Path))
	if !pathWithin(base, ask.target) {
		return true, nil
	}
	root, owner := base, 0
	if m.UserSubpath {
		root, owner = filepath.Join(base, ask.username), ask.uid
	}
	rel, err := filepath.Rel(root, ask.target)
	if err != nil || !filepath.IsLocal(rel) || !m.VisibleTo(ask.username) {
		return false, nil
	}
	if rel == "." {
		rel = ""
	}
	return s.Allowed(ctx, ask.uid, owner, m.Name, filepath.ToSlash(rel), ask.action, true)
}
